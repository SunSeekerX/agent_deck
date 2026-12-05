//go:build windows

package softwaremgr

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	winreg "golang.org/x/sys/windows/registry"
)

type windowsBackend struct{}

// NewPlatformBackend 返回 Windows 原生软件管理后端。
func NewPlatformBackend() Backend {
	return &windowsBackend{}
}

func hideConsole(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000, // CREATE_NO_WINDOW
	}
}

func (w *windowsBackend) IsElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// ScanWin32Registry 纯 Go 零子进程直读 HKLM(64/32) 与 HKCU 卸载注册表，毫秒级产出全量桌面软件列表。
func (w *windowsBackend) ScanWin32Registry(ctx context.Context) ([]SoftwareEntry, error) {
	roots := []struct {
		rootKey  winreg.Key
		rootName string
		regPath  string
		source   SoftwareSource
		arch     string
		scope    string
	}{
		{winreg.LOCAL_MACHINE, "HKLM", `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`, SourceWin32X64, "x64", "machine"},
		{winreg.LOCAL_MACHINE, "HKLM", `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`, SourceWin32X86, "x86", "machine"},
		{winreg.CURRENT_USER, "HKCU", `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`, SourceWin32User, "x64", "user"},
	}

	entries := make([]SoftwareEntry, 0, 256)
	seen := make(map[string]bool, 256)

	for _, r := range roots {
		if ctx.Err() != nil {
			return entries, ctx.Err()
		}
		k, err := winreg.OpenKey(r.rootKey, r.regPath, winreg.ENUMERATE_SUB_KEYS)
		if err != nil {
			continue
		}
		subNames, err := k.ReadSubKeyNames(-1)
		_ = k.Close()
		if err != nil {
			continue
		}

		for _, sub := range subNames {
			if ctx.Err() != nil {
				return entries, ctx.Err()
			}
			fullSubPath := r.regPath + `\` + sub
			sk, serr := winreg.OpenKey(r.rootKey, fullSubPath, winreg.QUERY_VALUE)
			if serr != nil {
				continue
			}

			disp, _, _ := sk.GetStringValue("DisplayName")
			disp = strings.TrimSpace(disp)
			if disp == "" {
				_ = sk.Close()
				continue
			}

			ver, _, _ := sk.GetStringValue("DisplayVersion")
			pub, _, _ := sk.GetStringValue("Publisher")
			dateRaw, _, _ := sk.GetStringValue("InstallDate")
			loc, _, _ := sk.GetStringValue("InstallLocation")
			ico, _, _ := sk.GetStringValue("DisplayIcon")
			uninst, _, _ := sk.GetStringValue("UninstallString")
			quietUninst, _, _ := sk.GetStringValue("QuietUninstallString")
			modifyPath, _, _ := sk.GetStringValue("ModifyPath")
			helpLink, _, _ := sk.GetStringValue("HelpLink")
			urlAbout, _, _ := sk.GetStringValue("URLInfoAbout")
			comments, _, _ := sk.GetStringValue("Comments")
			parentKey, _, _ := sk.GetStringValue("ParentKeyName")
			releaseType, _, _ := sk.GetStringValue("ReleaseType")
			innoHint, _, _ := sk.GetStringValue("Inno Setup: Setup Version")
			bundleCache, _, _ := sk.GetStringValue("BundleCachePath")
			estKB, _, estErr := sk.GetIntegerValue("EstimatedSize")
			sysCompVal, _, _ := sk.GetIntegerValue("SystemComponent")
			winInstVal, _, _ := sk.GetIntegerValue("WindowsInstaller")
			statInfo, statErr := sk.Stat()
			_ = sk.Close()

			// 过滤完全无卸载方式且标为系统更新补丁的噪声，仅保留可展示条目
			isUpdate := strings.TrimSpace(parentKey) != "" ||
				strings.EqualFold(strings.TrimSpace(releaseType), "Update") ||
				strings.EqualFold(strings.TrimSpace(releaseType), "Hotfix") ||
				strings.EqualFold(strings.TrimSpace(releaseType), "Security Update")
			isSys := sysCompVal == 1

			// 解析图标与可执行路径，必要时推断安装目录
			cleanLoc := cleanRawWinDir(loc)
			cleanIco, exePath := resolveDisplayIcon(ico)
			uninstExe, _ := SplitWindowsCommandLine(uninst)
			if cleanLoc == "" {
				if exePath != "" {
					cand := filepath.Dir(exePath)
					if !IsProtectedFilePath(cand) {
						cleanLoc = cand
					}
				} else if uninstExe != "" && !strings.EqualFold(filepath.Base(uninstExe), "msiexec.exe") {
					cand := filepath.Dir(uninstExe)
					if !IsProtectedFilePath(cand) && !strings.Contains(strings.ToLower(cand), `\package cache\`) {
						cleanLoc = cand
					}
				}
			}

			// 格式化安装日期，缺失时回退注册表键最后写入时间
			installDate := FormatInstallDate(dateRaw)
			if installDate == "" && statErr == nil && statInfo != nil {
				modTime := statInfo.ModTime()
				if modTime.Year() >= 2000 && modTime.Year() <= 2100 {
					installDate = modTime.Format("2006-01-02")
				}
			}

			var sizeBytes int64
			if estErr == nil && estKB > 0 && estKB < 1<<31 {
				sizeBytes = int64(estKB) * 1024
			}

			kind := DetectInstallerKind(uninst, quietUninst, sub, innoHint, bundleCache, winInstVal == 1, r.source)

			// 孤儿失效条目判定：非 MSI、非系统组件，且安装目录与卸载可执行文件均已不存在
			isOrphan := false
			if !isSys && !isUpdate && kind != InstallerMSI {
				uninstMissing := false
				if uninstExe != "" && filepath.IsAbs(uninstExe) {
					if _, err := os.Stat(uninstExe); os.IsNotExist(err) {
						uninstMissing = true
					}
				}
				locMissing := cleanLoc == ""
				if cleanLoc != "" {
					_, locErr := os.Stat(cleanLoc)
					locMissing = os.IsNotExist(locErr)
				}
				if uninstMissing && locMissing {
					isOrphan = true
				}
			}

			id := "reg:" + string(r.source) + ":" + sub
			dedupKey := strings.ToLower(disp + "|" + strings.TrimSpace(ver) + "|" + r.scope + "|" + strings.ToLower(cleanLoc))
			if seen[dedupKey] {
				continue
			}
			seen[dedupKey] = true

			entry := SoftwareEntry{
				ID:                   id,
				DisplayName:          disp,
				Version:              strings.TrimSpace(ver),
				Publisher:            strings.TrimSpace(pub),
				InstallDate:          installDate,
				InstallDateRaw:       strings.TrimSpace(dateRaw),
				SizeBytes:            sizeBytes,
				Source:               r.source,
				Arch:                 r.arch,
				Scope:                r.scope,
				InstallerKind:        kind,
				InstallLocation:      cleanLoc,
				DisplayIcon:          cleanIco,
				ExePath:              exePath,
				UninstallString:      strings.TrimSpace(uninst),
				QuietUninstallString: strings.TrimSpace(quietUninst),
				ModifyPath:           strings.TrimSpace(modifyPath),
				RegistryRoot:         r.rootName,
				RegistryKeyPath:      fullSubPath,
				RegistrySubKey:       sub,
				IsSystemComponent:    isSys,
				IsUpdate:             isUpdate,
				IsOrphaned:           isOrphan,
				HelpLink:             strings.TrimSpace(helpLink),
				URLInfoAbout:         strings.TrimSpace(urlAbout),
				Comments:             strings.TrimSpace(comments),
				WindowsInstaller:     winInstVal == 1,
				BundleCachePath:      strings.TrimSpace(bundleCache),
				InnoHint:             strings.TrimSpace(innoHint),
			}
			if prot, reason := IsProtectedApp(entry); prot {
				entry.IsProtected = true
				entry.ProtectedReason = reason
			}
			entries = append(entries, entry)
		}
	}

	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].SizeBytes != entries[j].SizeBytes {
			return entries[i].SizeBytes > entries[j].SizeBytes
		}
		return strings.ToLower(entries[i].DisplayName) < strings.ToLower(entries[j].DisplayName)
	})
	return entries, nil
}

// flexJSONString 兼容 PowerShell 5.1 将 .NET 枚举序列化为整数（如 Architecture=9）与 PowerShell 7 序列化为字符串。
type flexJSONString string

func (f *flexJSONString) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		*f = ""
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*f = flexJSONString(s)
		return nil
	}
	*f = flexJSONString(string(b))
	return nil
}

type appxRawItem struct {
	Name              string         `json:"Name"`
	PackageFullName   string         `json:"PackageFullName"`
	PackageFamilyName string         `json:"PackageFamilyName"`
	Version           string         `json:"Version"`
	Publisher         string         `json:"Publisher"`
	InstallLocation   string         `json:"InstallLocation"`
	Architecture      flexJSONString `json:"Architecture"`
	IsFramework       bool           `json:"IsFramework"`
	IsResourcePackage bool           `json:"IsResourcePackage"`
	NonRemovable      bool           `json:"NonRemovable"`
	SignatureKind     flexJSONString `json:"SignatureKind"`
}

// ScanAppXPackages 通过单次有界无黑框 PowerShell 枚举本机 Store / MSIX AppX 包，并解析 AppxManifest.xml 还原可读名称与 Logo PNG。
func (w *windowsBackend) ScanAppXPackages(ctx context.Context) ([]SoftwareEntry, error) {
	psExe := findPowerShellExe()
	if psExe == "" {
		return nil, errors.New("PowerShell is unavailable for AppX enumeration")
	}
	runCtx, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()

	// 单次管线采集全部必要属性，显式 ToString() 规避 PowerShell 5.1 枚举整数序列化差异
	script := `$ErrorActionPreference='Stop'; $ProgressPreference='SilentlyContinue'; [Console]::OutputEncoding=[System.Text.Encoding]::UTF8; ` +
		`$pkgs = Get-AppxPackage -ErrorAction Stop | ForEach-Object { [PSCustomObject]@{ ` +
		`Name=$_.Name; PackageFullName=$_.PackageFullName; PackageFamilyName=$_.PackageFamilyName; ` +
		`Version=$_.Version; Publisher=$_.Publisher; InstallLocation=$_.InstallLocation; ` +
		`Architecture="$($_.Architecture)"; IsFramework=[bool]$_.IsFramework; ` +
		`IsResourcePackage=[bool]$_.IsResourcePackage; NonRemovable=[bool]$_.NonRemovable; ` +
		`SignatureKind="$($_.SignatureKind)" } }; ` +
		`if ($null -eq $pkgs) { '[]' } else { @($pkgs) | ConvertTo-Json -Compress -Depth 2 }`

	output, err := runScanCommand(runCtx, psExe, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
	if err != nil {
		return nil, err
	}
	raw := bytes.TrimSpace(bytes.TrimPrefix([]byte(output), []byte{0xEF, 0xBB, 0xBF}))

	if len(raw) == 0 {
		return nil, errors.New("AppX enumeration returned no result")
	}

	var items []appxRawItem
	if raw[0] == '{' {
		var single appxRawItem
		if err := json.Unmarshal(raw, &single); err != nil {
			return nil, err
		}
		items = []appxRawItem{single}
	} else {
		if err := json.Unmarshal(raw, &items); err != nil {
			return nil, err
		}
	}

	out := make([]SoftwareEntry, 0, len(items))
	for _, it := range items {
		if it.IsResourcePackage || strings.TrimSpace(it.PackageFullName) == "" {
			continue
		}
		manifestName, manifestPub, logoPath := parseAppxManifest(it.InstallLocation)
		dispName := firstNonEmpty(manifestName, beautifyAppxName(it.Name))
		publisher := firstNonEmpty(manifestPub, cleanAppxPublisher(it.Publisher))
		arch := normalizeAppxArch(string(it.Architecture))
		installDate := ""
		if it.InstallLocation != "" {
			if fi, err := os.Stat(it.InstallLocation); err == nil {
				installDate = fi.ModTime().Format("2006-01-02")
			}
		}

		sig := strings.TrimSpace(string(it.SignatureKind))
		isSys := it.IsFramework || it.NonRemovable || strings.EqualFold(sig, "System") || sig == "4"
		entry := SoftwareEntry{
			ID:                "appx:" + it.PackageFullName,
			DisplayName:       dispName,
			Version:           strings.TrimSpace(it.Version),
			Publisher:         publisher,
			InstallDate:       installDate,
			Source:            SourceAppX,
			Arch:              arch,
			Scope:             "user",
			InstallerKind:     InstallerAppX,
			InstallLocation:   strings.TrimSpace(it.InstallLocation),
			DisplayIcon:       logoPath,
			PackageFullName:   strings.TrimSpace(it.PackageFullName),
			PackageFamilyName: strings.TrimSpace(it.PackageFamilyName),
			IsSystemComponent: isSys,
		}
		if it.NonRemovable {
			entry.IsProtected = true
			entry.ProtectedReason = "protected_windows_nonremovable"
		} else if prot, reason := IsProtectedApp(entry); prot {
			entry.IsProtected = true
			entry.ProtectedReason = reason
		}
		out = append(out, entry)
	}
	return out, nil
}

type appxManifestXML struct {
	Properties struct {
		DisplayName          string `xml:"DisplayName"`
		PublisherDisplayName string `xml:"PublisherDisplayName"`
		Logo                 string `xml:"Logo"`
	} `xml:"Properties"`
}

func parseAppxManifest(installDir string) (displayName, publisher, logoPath string) {
	installDir = strings.TrimSpace(installDir)
	if installDir == "" {
		return "", "", ""
	}
	raw, err := os.ReadFile(filepath.Join(installDir, "AppxManifest.xml"))
	if err != nil {
		return "", "", ""
	}
	var m appxManifestXML
	if err := xml.Unmarshal(raw, &m); err != nil {
		return "", "", ""
	}
	dn := strings.TrimSpace(m.Properties.DisplayName)
	if dn != "" && !strings.HasPrefix(strings.ToLower(dn), "ms-resource:") {
		displayName = dn
	}
	pub := strings.TrimSpace(m.Properties.PublisherDisplayName)
	if pub != "" && !strings.HasPrefix(strings.ToLower(pub), "ms-resource:") {
		publisher = pub
	}
	if relLogo := strings.TrimSpace(m.Properties.Logo); relLogo != "" {
		logoPath = resolveAppxLogoFile(installDir, relLogo)
	}
	return displayName, publisher, logoPath
}

// resolveAppxLogoFile 解析 AppX Logo 相对路径并自动寻找 scale-200 / scale-100 / targetsize-48 等变体 PNG。
func resolveAppxLogoFile(installDir, relLogo string) string {
	full := filepath.Join(installDir, filepath.FromSlash(strings.ReplaceAll(relLogo, `\`, "/")))
	if fi, err := os.Stat(full); err == nil && !fi.IsDir() {
		return full
	}
	ext := filepath.Ext(full)
	base := strings.TrimSuffix(full, ext)
	if ext == "" {
		ext = ".png"
	}
	candidates := []string{
		base + ".scale-200" + ext,
		base + ".scale-150" + ext,
		base + ".scale-125" + ext,
		base + ".scale-100" + ext,
		base + ".targetsize-48" + ext,
		base + ".targetsize-32" + ext,
		base + ".targetsize-24" + ext,
		base + ".scale-400" + ext,
	}
	for _, c := range candidates {
		if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
			return c
		}
	}
	// 兜底通配查找同目录前缀匹配的 PNG
	if matches, err := filepath.Glob(base + ".*" + ext); err == nil && len(matches) > 0 {
		for _, m := range matches {
			if !strings.Contains(strings.ToLower(m), "contrast") {
				return m
			}
		}
		return matches[0]
	}
	return ""
}

func beautifyAppxName(pkgName string) string {
	s := strings.TrimSpace(pkgName)
	if idx := strings.LastIndexByte(s, '.'); idx >= 0 && idx+1 < len(s) {
		short := s[idx+1:]
		if len(short) >= 3 {
			return short
		}
	}
	return s
}

func cleanAppxPublisher(pub string) string {
	s := strings.TrimSpace(pub)
	if strings.HasPrefix(strings.ToUpper(s), "CN=") {
		s = s[3:]
		if comma := strings.IndexByte(s, ','); comma > 0 {
			s = s[:comma]
		}
	}
	return strings.TrimSpace(s)
}

func normalizeAppxArch(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "x64", "amd64", "9":
		return "x64"
	case "x86", "0":
		return "x86"
	case "arm64", "12":
		return "arm64"
	case "neutral", "11":
		return "neutral"
	default:
		if raw == "" {
			return "neutral"
		}
		return strings.ToLower(raw)
	}
}

// ScanWinGetMatches 调用 winget list（带 12 秒有界超时与隐藏窗口）建立本机软件 ↔ WinGet 包 ID 与可更新版本映射。
func (w *windowsBackend) ScanWinGetMatches(ctx context.Context) ([]WinGetMatch, error) {
	wingetExe, err := exec.LookPath("winget.exe")
	if err != nil {
		return nil, errors.New("winget not installed")
	}
	runCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()

	output, err := runScanCommand(runCtx, wingetExe, "list", "--disable-interactivity", "--accept-source-agreements")
	if err != nil {
		return nil, fmt.Errorf("winget list failed: %w", err)
	}

	if !hasWinGetTable(output) {
		return nil, errors.New("winget list returned no complete package table")
	}
	return ParseWinGetListOutput(output), nil
}

// MeasureDirSize 有界测量软件安装目录占用（最多 25,000 文件或 1.5s）；
// 返回 exact=false 表示触发了截断上限，调用方绝不可将其覆盖为精确值。
func (w *windowsBackend) MeasureDirSize(ctx context.Context, dir string) (int64, bool, error) {
	clean := cleanRawWinDir(dir)
	if clean == "" || IsProtectedFilePath(clean) {
		return 0, false, nil
	}
	fi, err := os.Stat(clean)
	if err != nil || !fi.IsDir() {
		return 0, false, err
	}
	deadline := time.Now().Add(1500 * time.Millisecond)
	var total int64
	files := 0
	truncated := false
	const maxFiles = 25000

	_ = filepath.WalkDir(clean, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			truncated = true
			return nil
		}
		if ctx.Err() != nil || files >= maxFiles || time.Now().After(deadline) {
			truncated = true
			return filepath.SkipAll
		}
		if d.IsDir() {
			return nil
		}
		if info, ierr := d.Info(); ierr == nil {
			total += info.Size()
			files++
		} else {
			truncated = true
		}
		return nil
	})
	return total, !truncated, ctx.Err()
}

// IsEntryStillRegistered 检查软件条目在执行卸载后是否仍存在于注册表或 AppX 中。
func (w *windowsBackend) IsEntryStillRegistered(parent context.Context, entry SoftwareEntry) (bool, error) {
	if err := parent.Err(); err != nil {
		return false, err
	}
	if entry.Source == SourceAppX {
		psExe := findPowerShellExe()
		if psExe == "" || entry.PackageFullName == "" {
			return false, errors.New("cannot query AppX registration without PowerShell and package identity")
		}
		ctx, cancel := context.WithTimeout(parent, 5*time.Second)
		defer cancel()
		escaped := strings.ReplaceAll(entry.PackageFullName, "'", "''")
		out, err := runScanCommand(ctx, psExe, "-NoProfile", "-NonInteractive", "-Command",
			`$ErrorActionPreference='Stop'; if (Get-AppxPackage -ErrorAction Stop | Where-Object { $_.PackageFullName -eq '`+escaped+`' }) { 'YES' } else { 'NO' }`)

		if err != nil {
			return false, fmt.Errorf("query AppX registration: %w", err)
		}
		switch strings.TrimSpace(strings.TrimPrefix(string(out), "\ufeff")) {
		case "YES":
			return true, nil
		case "NO":
			return false, nil
		default:
			return false, errors.New("invalid AppX registration response")
		}
	}

	rootKey, ok := parseRegistryRoot(entry.RegistryRoot)
	if !ok || entry.RegistryKeyPath == "" {
		return false, errors.New("software registration identity is missing")
	}
	k, err := winreg.OpenKey(rootKey, entry.RegistryKeyPath, winreg.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return false, nil
		}
		return false, fmt.Errorf("read software registration: %w", err)
	}
	_ = k.Close()
	return true, nil
}

func hasWinGetTable(output string) bool {
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if len(line) >= 10 && strings.Count(line, "-") == len(line) {
			return true
		}
	}
	return false
}

func parseRegistryRoot(root string) (winreg.Key, bool) {
	switch strings.ToUpper(strings.TrimSpace(root)) {
	case "HKLM", "HKEY_LOCAL_MACHINE":
		return winreg.LOCAL_MACHINE, true
	case "HKCU", "HKEY_CURRENT_USER":
		return winreg.CURRENT_USER, true
	default:
		return 0, false
	}
}

func cleanRawWinDir(raw string) string {
	s := ExpandWinEnvVars(strings.Trim(strings.TrimSpace(raw), `"`))
	if s == "" {
		return ""
	}
	s = strings.TrimRight(filepath.Clean(s), `\`)
	if len(s) == 2 && s[1] == ':' {
		return s + `\`
	}
	return s
}

func resolveDisplayIcon(raw string) (iconSpec, exePath string) {
	s := ExpandWinEnvVars(strings.TrimSpace(raw))
	if s == "" {
		return "", ""
	}
	s = strings.Trim(s, `"`)
	pathPart := s
	if comma := strings.LastIndexByte(s, ','); comma > 0 {
		if _, err := strconv.Atoi(strings.TrimSpace(s[comma+1:])); err == nil {
			pathPart = strings.Trim(strings.TrimSpace(s[:comma]), `"`)
		}
	}
	if _, err := os.Stat(pathPart); err != nil {
		return "", ""
	}
	low := strings.ToLower(pathPart)
	if strings.HasSuffix(low, ".exe") {
		return s, pathPart
	}
	if strings.HasSuffix(low, ".ico") || strings.HasSuffix(low, ".dll") || strings.HasSuffix(low, ".png") {
		return s, ""
	}
	return "", ""
}

func findPowerShellExe() string {
	if p, err := exec.LookPath("powershell.exe"); err == nil {
		return p
	}
	if p, err := exec.LookPath("pwsh.exe"); err == nil {
		return p
	}
	return ""
}
