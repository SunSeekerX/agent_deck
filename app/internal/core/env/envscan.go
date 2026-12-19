package envscan

import (
	"fmt"
	"path/filepath"
	"strings"
)

// Kind 描述目标运行环境类别（预留 KindSSH 供集合工作台远程扩展）
type Kind string

const (
	KindWindows Kind = "windows"
	KindWSL     Kind = "wsl"
	KindLinux   Kind = "linux"
	KindDarwin  Kind = "darwin"
	KindSSH     Kind = "ssh"
)

// Environment 表示一个可扫描和管理 Agent 配置/会话的目标运行环境
type Environment struct {
	ID              string `json:"id"`
	Kind            Kind   `json:"kind"`
	Label           string `json:"label"`
	Distro          string `json:"distro,omitempty"`
	OSFamily        string `json:"osFamily,omitempty"`     // windows11 | windows10 | ubuntu | debian | arch | fedora | kali | alpine | opensuse | nixos | rocky | almalinux | centos | redhat | manjaro | gentoo | mint | popos | freebsd | macos | docker | linux
	OSVersion       string `json:"osVersion,omitempty"`    // 如 "10 22H2" / "11 24H2" / "24.04" / "12" / "Tumbleweed"
	OSPrettyName    string `json:"osPrettyName,omitempty"` // 完整系统版本描述
	HomeDir         string `json:"homeDir"`
	AppDataDir      string `json:"appDataDir,omitempty"`
	LocalAppDataDir string `json:"localAppDataDir,omitempty"`
	XDGConfigDir    string `json:"xdgConfigDir,omitempty"`
	XDGDataDir      string `json:"xdgDataDir,omitempty"`
	SSHHost         string `json:"sshHost,omitempty"`
	IsPrimary       bool   `json:"isPrimary"`
	Available       bool   `json:"available"`
}

// Discover 探测当前机器所有可用环境（Windows 本机 + 可选 WSL 发行版）
func Discover(includeWSL bool) []Environment {
	return discoverOS(includeWSL)
}

// JoinHome 拼接相对于目标环境主目录的路径
func (e Environment) JoinHome(elem ...string) string {
	if e.HomeDir == "" {
		return ""
	}
	parts := append([]string{e.HomeDir}, elem...)
	return filepath.Join(parts...)
}

// JoinAppData 拼接相对于目标环境 AppData / Application Support 目录的路径
func (e Environment) JoinAppData(elem ...string) string {
	base := e.AppDataDir
	if base == "" {
		base = e.XDGConfigDir
	}
	if base == "" {
		return ""
	}
	parts := append([]string{base}, elem...)
	return filepath.Join(parts...)
}

// JoinLocalAppData 拼接相对于目标环境 LocalAppData（Windows）或 XDG Data（Unix/WSL）目录的路径
func (e Environment) JoinLocalAppData(elem ...string) string {
	base := e.LocalAppDataDir
	if base == "" && e.Kind == KindWindows && e.HomeDir != "" {
		base = filepath.Join(e.HomeDir, "AppData", "Local")
	}
	if base == "" {
		base = e.XDGDataDir
	}
	if base == "" && e.HomeDir != "" {
		base = filepath.Join(e.HomeDir, ".local", "share")
	}
	if base == "" {
		return ""
	}
	parts := append([]string{base}, elem...)
	return filepath.Join(parts...)
}

// JoinXDGConfig 拼接目标环境 XDG 配置目录路径（默认 ~/.config）
func (e Environment) JoinXDGConfig(elem ...string) string {
	base := e.XDGConfigDir
	if base == "" && e.HomeDir != "" {
		base = filepath.Join(e.HomeDir, ".config")
	}
	if base == "" {
		return ""
	}
	parts := append([]string{base}, elem...)
	return filepath.Join(parts...)
}

// JoinXDGData 拼接目标环境 XDG 数据目录路径（默认 ~/.local/share）
func (e Environment) JoinXDGData(elem ...string) string {
	base := e.XDGDataDir
	if base == "" && e.HomeDir != "" {
		base = filepath.Join(e.HomeDir, ".local", "share")
	}
	if base == "" {
		return ""
	}
	parts := append([]string{base}, elem...)
	return filepath.Join(parts...)
}

// IsWSLPath 判断给定路径是否属于 Windows 访问的 WSL UNC 路径
func IsWSLPath(p string) bool {
	lower := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(p), "/", `\`))
	return strings.HasPrefix(lower, `\\wsl.localhost\`) || strings.HasPrefix(lower, `\\wsl$\`)
}

// ToWSLUnixPath 将 \\wsl.localhost\<distro>\home\user\... 转为 Linux 侧 /home/user/... 路径
func ToWSLUnixPath(p string) (distro, unixPath string, ok bool) {
	norm := strings.ReplaceAll(strings.TrimSpace(p), "/", `\`)
	lower := strings.ToLower(norm)
	var rest string
	switch {
	case strings.HasPrefix(lower, `\\wsl.localhost\`):
		rest = norm[len(`\\wsl.localhost\`):]
	case strings.HasPrefix(lower, `\\wsl$\`):
		rest = norm[len(`\\wsl$\`):]
	default:
		return "", "", false
	}
	parts := strings.SplitN(rest, `\`, 2)
	if len(parts) == 0 || parts[0] == "" {
		return "", "", false
	}
	distro = parts[0]
	if len(parts) == 1 || parts[1] == "" {
		return distro, "/", true
	}
	unixPath = "/" + strings.ReplaceAll(parts[1], `\`, "/")
	return distro, unixPath, true
}

// WindowsDriveToWSLPath converts a Windows drive path (e.g. D:\code\proj) to /mnt/d/code/proj.
func WindowsDriveToWSLPath(p string) (string, bool) {
	trimmed := strings.TrimSpace(p)
	if len(trimmed) < 2 || trimmed[1] != ':' {
		return "", false
	}
	drive := trimmed[0]
	if !((drive >= 'A' && drive <= 'Z') || (drive >= 'a' && drive <= 'z')) {
		return "", false
	}
	rest := strings.ReplaceAll(trimmed[2:], `\`, "/")
	rest = strings.TrimLeft(rest, "/")
	letter := strings.ToLower(string(drive))
	if rest == "" {
		return "/mnt/" + letter, true
	}
	return "/mnt/" + letter + "/" + rest, true
}

// WSLMountToWindowsPath converts /mnt/<drive>/... to <DRIVE>:\...
func WSLMountToWindowsPath(p string) (string, bool) {
	norm := strings.ReplaceAll(strings.TrimSpace(p), `\`, "/")
	if !strings.HasPrefix(strings.ToLower(norm), "/mnt/") || len(norm) < 6 {
		return "", false
	}
	drive := norm[5]
	if !((drive >= 'a' && drive <= 'z') || (drive >= 'A' && drive <= 'Z')) {
		return "", false
	}
	if len(norm) > 6 && norm[6] != '/' {
		return "", false
	}
	letter := strings.ToUpper(string(drive))
	if len(norm) <= 7 {
		return letter + `:\`, true
	}
	rest := strings.ReplaceAll(norm[7:], "/", `\`)
	return letter + `:\` + rest, true
}

// WSLUnixToUNCPath converts a WSL distro + unix path to \\wsl.localhost\<distro>\...
func WSLUnixToUNCPath(distro, unixPath string) string {
	d := strings.TrimSpace(distro)
	u := strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(unixPath), `\`, "/"), "/")
	if d == "" {
		return unixPath
	}
	if u == "" {
		return `\\wsl.localhost\` + d
	}
	return `\\wsl.localhost\` + d + `\` + strings.ReplaceAll(u, "/", `\`)
}

// TranslatePathForEnv converts rawPath (Windows drive path, /mnt/<drive>/..., or \\wsl.localhost\<distro>\...)
// into the path format consumable by processes executing inside target (Windows host, any WSL distro, or Linux/macOS).
func TranslatePathForEnv(rawPath string, target Environment) (string, error) {
	p := strings.TrimSpace(rawPath)
	if p == "" {
		return "", fmt.Errorf("empty path")
	}
	switch target.Kind {
	case KindWSL:
		if distro, unixPath, ok := ToWSLUnixPath(p); ok {
			if target.Distro != "" && !strings.EqualFold(distro, target.Distro) {
				return "", fmt.Errorf("path belongs to WSL distro %q, cannot directly execute inside %q", distro, target.Distro)
			}
			return unixPath, nil
		}
		if wslPath, ok := WindowsDriveToWSLPath(p); ok {
			return wslPath, nil
		}
		if strings.HasPrefix(p, "/") {
			return p, nil
		}
		return "", fmt.Errorf("unsupported path %q for WSL target %q", p, target.Distro)

	case KindWindows:
		if distro, unixPath, ok := ToWSLUnixPath(p); ok {
			if winPath, okMount := WSLMountToWindowsPath(unixPath); okMount {
				return winPath, nil
			}
			return WSLUnixToUNCPath(distro, unixPath), nil
		}
		if winPath, ok := WSLMountToWindowsPath(p); ok {
			return winPath, nil
		}
		if len(p) >= 2 && p[1] == ':' {
			return strings.ReplaceAll(p, "/", `\`), nil
		}
		if strings.HasPrefix(p, "/") {
			return "", fmt.Errorf("unix-only path %q has no Windows drive mapping; use a /mnt/<drive> or \\\\wsl.localhost\\\\<distro> path", p)
		}
		return p, nil

	default:
		if _, unixPath, ok := ToWSLUnixPath(p); ok {
			return unixPath, nil
		}
		if wslPath, ok := WindowsDriveToWSLPath(p); ok {
			return wslPath, nil
		}
		return p, nil
	}
}

// CanonicalizeProjectPath normalizes a bare WSL Linux path (e.g. /home/ssx/proj, excluding /mnt/<drive>)
// into an unambiguous \\wsl.localhost\<distro>\... UNC path bound to sourceEnv so Git and cross-distro
// validation never silently target a different WSL distro.
func CanonicalizeProjectPath(rawPath string, sourceEnv Environment) string {
	p := strings.TrimSpace(rawPath)
	if p == "" {
		return ""
	}
	if IsWSLPath(p) {
		return p
	}
	if _, ok := WSLMountToWindowsPath(p); ok {
		return p
	}
	if sourceEnv.Kind == KindWSL && sourceEnv.Distro != "" && strings.HasPrefix(p, "/") {
		return WSLUnixToUNCPath(sourceEnv.Distro, p)
	}
	return p
}

// TranslatePathBetweenEnvs validates cross-environment path compatibility before translating rawPath
// into target's format. A bare Linux path belonging to one WSL distro cannot be used inside another distro.
func TranslatePathBetweenEnvs(rawPath string, sourceEnv, targetEnv Environment) (string, error) {
	canon := CanonicalizeProjectPath(rawPath, sourceEnv)
	return TranslatePathForEnv(canon, targetEnv)
}

// OSReleaseInfo 封装解析自 Linux /etc/os-release 的系统发行版与版本信息
type OSReleaseInfo struct {
	ID         string
	IDLike     string
	VersionID  string
	PrettyName string
}

// ParseOSRelease 解析标准 Linux /etc/os-release 文本
func ParseOSRelease(raw string) OSReleaseInfo {
	var info OSReleaseInfo
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		switch k {
		case "ID":
			info.ID = strings.ToLower(v)
		case "ID_LIKE":
			info.IDLike = strings.ToLower(v)
		case "VERSION_ID":
			info.VersionID = v
		case "PRETTY_NAME":
			info.PrettyName = v
		}
	}
	return info
}

// ResolveOSInfo 综合环境类别、发行版名、环境 ID/标签及 /etc/os-release 推断标准 OS 家族标识与简短版本号
func ResolveOSInfo(kind Kind, distro, envID, envLabel string, osRel OSReleaseInfo) (family, version string) {
	version = strings.TrimSpace(osRel.VersionID)
	candidates := []string{
		osRel.ID,
		distro,
		envID,
		envLabel,
		osRel.IDLike,
		osRel.PrettyName,
	}

	// 先匹配具体的 Linux/BSD/macOS/Docker 发行版
	for _, raw := range candidates {
		if f := matchDistroFamily(raw); f != "" {
			family = f
			break
		}
	}

	if family == "" {
		switch kind {
		case KindWindows:
			combined := strings.ToLower(distro + " " + envLabel + " " + osRel.PrettyName)
			if strings.Contains(combined, "11") {
				family = "windows11"
			} else {
				family = "windows10"
			}
		case KindDarwin:
			family = "macos"
		case KindWSL, KindLinux:
			family = "linux"
		default:
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(envID)), "wsl:") {
				family = "linux"
			} else if strings.EqualFold(strings.TrimSpace(envID), "windows") {
				family = "windows10"
			} else {
				family = "linux"
			}
		}
	}

	// 若未从 os-release 拿到版本号，尝试从发行版名或标签中提取（如 Ubuntu-24.04 / Debian-12 / Tumbleweed / Leap-15.6）
	if version == "" {
		version = extractVersionHint(distro)
		if version == "" {
			version = extractVersionHint(envLabel)
		}
	}
	return family, version
}

func matchDistroFamily(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	switch {
	case strings.Contains(s, "ubuntu") || strings.Contains(s, "kubuntu") || strings.Contains(s, "xubuntu") || strings.Contains(s, "lubuntu"):
		return "ubuntu"
	case strings.Contains(s, "debian") || strings.Contains(s, "raspbian") || strings.Contains(s, "devuan"):
		return "debian"
	case strings.Contains(s, "kali"):
		return "kali"
	case strings.Contains(s, "manjaro"):
		return "manjaro"
	case strings.Contains(s, "arch") || strings.Contains(s, "endeavouros") || strings.Contains(s, "cachyos") || strings.Contains(s, "garuda") || strings.Contains(s, "artix"):
		return "arch"
	case strings.Contains(s, "fedora") || strings.Contains(s, "nobara"):
		return "fedora"
	case strings.Contains(s, "alpine"):
		return "alpine"
	case strings.Contains(s, "opensuse") || strings.Contains(s, "tumbleweed") || strings.Contains(s, "sles") || strings.Contains(s, "suse"):
		return "opensuse"
	case strings.Contains(s, "nixos") || s == "nix":
		return "nixos"
	case strings.Contains(s, "rocky"):
		return "rocky"
	case strings.Contains(s, "alma"):
		return "almalinux"
	case strings.Contains(s, "centos"):
		return "centos"
	case strings.Contains(s, "rhel") || strings.Contains(s, "redhat") || strings.Contains(s, "red hat") || strings.Contains(s, "oracle") || s == "ol" || strings.Contains(s, "amzn"):
		return "redhat"
	case strings.Contains(s, "gentoo"):
		return "gentoo"
	case strings.Contains(s, "mint"):
		return "mint"
	case strings.Contains(s, "pop!_os") || strings.Contains(s, "popos") || s == "pop":
		return "popos"
	case strings.Contains(s, "freebsd"):
		return "freebsd"
	case strings.Contains(s, "darwin") || strings.Contains(s, "macos") || strings.Contains(s, "mac os"):
		return "macos"
	case strings.Contains(s, "docker") || strings.Contains(s, "podman"):
		return "docker"
	case strings.Contains(s, "windows 11") || strings.Contains(s, "win11") || s == "windows11":
		return "windows11"
	case strings.Contains(s, "windows 10") || strings.Contains(s, "win10") || s == "windows10":
		return "windows10"
	default:
		return ""
	}
}

func extractVersionHint(text string) string {
	s := strings.TrimSpace(text)
	if s == "" {
		return ""
	}
	lower := strings.ToLower(s)
	if strings.Contains(lower, "tumbleweed") {
		return "Tumbleweed"
	}
	if strings.Contains(lower, "rolling") {
		return "Rolling"
	}
	// 提取类似 24.04 / 22.04 / 15.6 / 9_1 / 12 的数字版本段
	for _, tok := range strings.FieldsFunc(s, func(r rune) bool {
		return r == '-' || r == ' ' || r == '_' || r == '(' || r == ')' || r == '/'
	}) {
		if len(tok) == 0 || tok[0] < '0' || tok[0] > '9' {
			continue
		}
		valid := true
		for _, r := range tok {
			if !((r >= '0' && r <= '9') || r == '.' || r == 'H' || r == 'h') {
				valid = false
				break
			}
		}
		if valid {
			return tok
		}
	}
	return ""
}
