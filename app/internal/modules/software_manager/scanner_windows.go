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
	"sync"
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

type win32UninstallRoot struct {
	rootKey  winreg.Key
	rootName string
	regPath  string
	source   SoftwareSource
	arch     string
	scope    string
}

var win32UninstallRoots = []win32UninstallRoot{
	{winreg.LOCAL_MACHINE, "HKLM", `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`, SourceWin32X64, "x64", "machine"},
	{winreg.LOCAL_MACHINE, "HKLM", `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`, SourceWin32X86, "x86", "machine"},
	{winreg.CURRENT_USER, "HKCU", `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`, SourceWin32User, "x64", "user"},
}

// readWin32UninstallEntry 读取单个 Win32 Uninstall 注册表子键并构造完整 SoftwareEntry（供全量扫描与单键孤儿复核共用）。
func readWin32UninstallEntry(r win32UninstallRoot, fullSubPath, sub string) (SoftwareEntry, bool) {
	sk, serr := winreg.OpenKey(r.rootKey, fullSubPath, winreg.QUERY_VALUE)
	if serr != nil {
		return SoftwareEntry{}, false
	}

	disp, _, _ := sk.GetStringValue("DisplayName")
	disp = strings.TrimSpace(disp)
	if disp == "" {
		_ = sk.Close()
		return SoftwareEntry{}, false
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

	entry := SoftwareEntry{
		ID:                   "reg:" + string(r.source) + ":" + sub,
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
	return entry, true
}

// ScanWin32Registry 纯 Go 零子进程直读 HKLM(64/32) 与 HKCU 卸载注册表，毫秒级产出全量桌面软件列表。
func (w *windowsBackend) ScanWin32Registry(ctx context.Context) ([]SoftwareEntry, error) {
	entries := make([]SoftwareEntry, 0, 256)
	seen := make(map[string]bool, 256)

	for _, r := range win32UninstallRoots {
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
			entry, ok := readWin32UninstallEntry(r, fullSubPath, sub)
			if !ok {
				continue
			}

			dedupKey := strings.ToLower(entry.DisplayName + "|" + entry.Version + "|" + r.scope + "|" + strings.ToLower(entry.InstallLocation))
			if seen[dedupKey] {
				continue
			}
			seen[dedupKey] = true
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

const (
	appxUserRepoRegPath      = `SOFTWARE\Classes\Local Settings\Software\Microsoft\Windows\CurrentVersion\AppModel\Repository\Packages`
	appxAllUserStoreBasePath = `SOFTWARE\Microsoft\Windows\CurrentVersion\Appx\AppxAllUserStore`
	appxManifestWorkers      = 8
)

type appxRegCandidate struct {
	fullName        string
	installLocation string
	regDisplayName  string
	regModTime      time.Time
}

type parsedAppxFullName struct {
	Name              string
	Version           string
	Arch              string
	ResourceID        string
	PublisherID       string
	PackageFamilyName string
}

// parseAppxFullName 按 MSIX PackageFullName 规范（<Name>_<Version>_<Arch>_<ResourceId>_<PublisherId>）从右向左无歧义拆分字段。
func parseAppxFullName(fullName string) (parsedAppxFullName, bool) {
	full := strings.TrimSpace(fullName)
	idx4 := strings.LastIndexByte(full, '_')
	if idx4 <= 0 || idx4+1 >= len(full) {
		return parsedAppxFullName{}, false
	}
	idx3 := strings.LastIndexByte(full[:idx4], '_')
	if idx3 <= 0 {
		return parsedAppxFullName{}, false
	}
	idx2 := strings.LastIndexByte(full[:idx3], '_')
	if idx2 <= 0 {
		return parsedAppxFullName{}, false
	}
	idx1 := strings.LastIndexByte(full[:idx2], '_')
	if idx1 <= 0 {
		return parsedAppxFullName{}, false
	}
	name := full[:idx1]
	ver := full[idx1+1 : idx2]
	arch := full[idx2+1 : idx3]
	resID := full[idx3+1 : idx4]
	pubID := full[idx4+1:]
	if name == "" || ver == "" || pubID == "" {
		return parsedAppxFullName{}, false
	}
	return parsedAppxFullName{
		Name:              name,
		Version:           ver,
		Arch:              arch,
		ResourceID:        resID,
		PublisherID:       pubID,
		PackageFamilyName: name + "_" + pubID,
	}, true
}

func currentUserSIDString() string {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || tu == nil || tu.User.Sid == nil {
		return ""
	}
	return tu.User.Sid.String()
}

func isSystemAppXLocation(installLoc string) bool {
	if installLoc == "" {
		return false
	}
	low := strings.ToLower(filepath.Clean(installLoc))
	sysRoot := strings.ToLower(strings.TrimRight(filepath.Clean(firstNonEmpty(os.Getenv("SystemRoot"), os.Getenv("WINDIR"), `C:\Windows`)), `\`))
	if sysRoot != "" && strings.HasPrefix(low, sysRoot+`\`) {
		return true
	}
	return strings.Contains(low, `\windows\systemapps\`) ||
		strings.Contains(low, `\windows\immersivecontrolpanel`) ||
		strings.Contains(low, `\windows\printdialog`)
}

// ScanAppXPackages 优先直读 Windows AppModel / AppxAllUserStore 注册表 + 8 Worker 并发解析 AppxManifest.xml（零 PowerShell 冷启），
// 系统/框架组件延迟按需解析 Logo；仅在注册表路径不可用或返回空时平滑回退 PowerShell Get-AppxPackage。
func (w *windowsBackend) ScanAppXPackages(ctx context.Context) ([]SoftwareEntry, error) {
	if entries, err := w.scanAppXPackagesViaRegistry(ctx); err == nil && len(entries) > 0 {
		return entries, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return w.scanAppXPackagesViaPowerShell(ctx)
}

func (w *windowsBackend) scanAppXPackagesViaRegistry(ctx context.Context) ([]SoftwareEntry, error) {
	candsByFull := make(map[string]*appxRegCandidate, 160)
	order := make([]string, 0, 160)

	addCand := func(full, loc, disp string, mod time.Time) {
		full = strings.TrimSpace(full)
		if full == "" {
			return
		}
		if existing, ok := candsByFull[full]; ok {
			if existing.installLocation == "" && loc != "" {
				existing.installLocation = loc
			}
			if existing.regDisplayName == "" && disp != "" {
				existing.regDisplayName = disp
			}
			if existing.regModTime.IsZero() && !mod.IsZero() {
				existing.regModTime = mod
			}
			return
		}
		c := &appxRegCandidate{
			fullName:        full,
			installLocation: loc,
			regDisplayName:  disp,
			regModTime:      mod,
		}
		candsByFull[full] = c
		order = append(order, full)
	}

	// 1. 当前用户权威 AppX 仓库：HKCU\...\AppModel\Repository\Packages
	if k, err := winreg.OpenKey(winreg.CURRENT_USER, appxUserRepoRegPath, winreg.ENUMERATE_SUB_KEYS); err == nil {
		subNames, rerr := k.ReadSubKeyNames(-1)
		_ = k.Close()
		if rerr == nil {
			for _, sub := range subNames {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				var loc, disp string
				var mod time.Time
				if sk, serr := winreg.OpenKey(winreg.CURRENT_USER, appxUserRepoRegPath+`\`+sub, winreg.QUERY_VALUE); serr == nil {
					loc, _, _ = sk.GetStringValue("PackageRootFolder")
					disp, _, _ = sk.GetStringValue("DisplayName")
					if st, stErr := sk.Stat(); stErr == nil && st != nil {
						mod = st.ModTime()
					}
					_ = sk.Close()
				}
				addCand(sub, strings.TrimSpace(loc), strings.TrimSpace(disp), mod)
			}
		}
	}

	// 2. 补充当前用户 SID 在 HKLM\...\AppxAllUserStore\<SID> 下的记录（或补全缺失的 PackageRootFolder）
	if sid := currentUserSIDString(); sid != "" {
		sidPath := appxAllUserStoreBasePath + `\` + sid
		if k, err := winreg.OpenKey(winreg.LOCAL_MACHINE, sidPath, winreg.ENUMERATE_SUB_KEYS); err == nil {
			subNames, rerr := k.ReadSubKeyNames(-1)
			_ = k.Close()
			if rerr == nil {
				for _, sub := range subNames {
					if ctx.Err() != nil {
						return nil, ctx.Err()
					}
					var loc string
					var mod time.Time
					if sk, serr := winreg.OpenKey(winreg.LOCAL_MACHINE, sidPath+`\`+sub, winreg.QUERY_VALUE); serr == nil {
						if p, _, perr := sk.GetStringValue("Path"); perr == nil && strings.TrimSpace(p) != "" {
							loc = dirFromManifestOrFolder(p)
						}
						if st, stErr := sk.Stat(); stErr == nil && st != nil {
							mod = st.ModTime()
						}
						_ = sk.Close()
					}
					addCand(sub, loc, "", mod)
				}
			}
		}
	}

	// 3. 若部分已登记包缺少 InstallLocation，或用户级键为空，则查阅 AppxAllUserStore\Applications 补全路径
	needAppsLookup := len(order) == 0
	if !needAppsLookup {
		for _, c := range candsByFull {
			if c.installLocation == "" {
				needAppsLookup = true
				break
			}
		}
	}
	if needAppsLookup {
		appsPath := appxAllUserStoreBasePath + `\Applications`
		if k, err := winreg.OpenKey(winreg.LOCAL_MACHINE, appsPath, winreg.ENUMERATE_SUB_KEYS); err == nil {
			subNames, rerr := k.ReadSubKeyNames(-1)
			_ = k.Close()
			if rerr == nil {
				userHadEntries := len(order) > 0
				for _, sub := range subNames {
					if ctx.Err() != nil {
						return nil, ctx.Err()
					}
					existing, has := candsByFull[sub]
					if userHadEntries && (!has || existing.installLocation != "") {
						continue
					}
					var loc string
					var mod time.Time
					if sk, serr := winreg.OpenKey(winreg.LOCAL_MACHINE, appsPath+`\`+sub, winreg.QUERY_VALUE); serr == nil {
						if p, _, perr := sk.GetStringValue("Path"); perr == nil && strings.TrimSpace(p) != "" {
							loc = dirFromManifestOrFolder(p)
						}
						if st, stErr := sk.Stat(); stErr == nil && st != nil {
							mod = st.ModTime()
						}
						_ = sk.Close()
					}
					if userHadEntries {
						existing.installLocation = loc
					} else {
						addCand(sub, loc, "", mod)
					}
				}
			}
		}
	}

	if len(order) == 0 {
		return nil, errors.New("AppX registry returned no packages")
	}

	cands := make([]*appxRegCandidate, 0, len(order))
	for _, full := range order {
		cands = append(cands, candsByFull[full])
	}

	// 4. 有界 8 Worker 并行解析 AppxManifest.xml；系统/框架组件延迟 Logo 解析（仅保存 AppXLogoRel 供 UI 按需懒加载）
	results := make([]SoftwareEntry, len(cands))
	valid := make([]bool, len(cands))
	workers := appxManifestWorkers
	if len(cands) < workers {
		workers = len(cands)
	}
	idxCh := make(chan int, len(cands))
	for i := range cands {
		idxCh <- i
	}
	close(idxCh)

	var wg sync.WaitGroup
	wg.Add(workers)
	for wIdx := 0; wIdx < workers; wIdx++ {
		go func() {
			defer wg.Done()
			for i := range idxCh {
				if ctx.Err() != nil {
					return
				}
				entry, ok := buildAppXEntryFromRegistryCandidate(cands[i])
				if ok {
					results[i] = entry
					valid[i] = true
				}
			}
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	out := make([]SoftwareEntry, 0, len(cands))
	for i, ok := range valid {
		if ok {
			out = append(out, results[i])
		}
	}
	if len(out) == 0 {
		return nil, errors.New("AppX registry produced no valid packages")
	}
	return out, nil
}

func dirFromManifestOrFolder(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	if strings.EqualFold(filepath.Base(p), "AppxManifest.xml") {
		return filepath.Dir(p)
	}
	return p
}

func buildAppXEntryFromRegistryCandidate(c *appxRegCandidate) (SoftwareEntry, bool) {
	parsed, ok := parseAppxFullName(c.fullName)
	if !ok {
		return SoftwareEntry{}, false
	}
	// 资源分包（split.scale-* / split.language-*）直接跳过，避免无谓读盘
	if strings.HasPrefix(strings.ToLower(parsed.ResourceID), "split.") {
		return SoftwareEntry{}, false
	}

	installLoc := strings.TrimSpace(c.installLocation)
	meta := parseAppxManifestMeta(installLoc)
	if meta.IsResourcePackage {
		return SoftwareEntry{}, false
	}

	pkgName := firstNonEmpty(meta.IdentityName, parsed.Name)
	ver := firstNonEmpty(meta.IdentityVersion, parsed.Version)
	arch := normalizeAppxArch(firstNonEmpty(meta.IdentityArch, parsed.Arch))
	regDisp := strings.TrimSpace(c.regDisplayName)
	if strings.HasPrefix(regDisp, "@{") || strings.HasPrefix(strings.ToLower(regDisp), "ms-resource:") {
		regDisp = ""
	}
	dispName := firstNonEmpty(meta.DisplayName, regDisp, beautifyAppxName(pkgName))
	publisher := firstNonEmpty(meta.PublisherDisplayName, cleanAppxPublisher(meta.IdentityPublisher))

	installDate := ""
	if installLoc != "" {
		if fi, err := os.Stat(installLoc); err == nil {
			installDate = fi.ModTime().Format("2006-01-02")
		}
	}
	if installDate == "" && !c.regModTime.IsZero() && c.regModTime.Year() >= 2000 && c.regModTime.Year() <= 2100 {
		installDate = c.regModTime.Format("2006-01-02")
	}

	nonRemovable := isSystemAppXLocation(installLoc)
	isSys := meta.IsFramework || nonRemovable

	// 仅对默认展示的非系统 Store 应用预解析 Logo（单次 ReadDir）；系统/框架组件保留 AppXLogoRel 由 UI 按需懒解析
	logoPath := ""
	if !isSys && meta.LogoRel != "" && installLoc != "" {
		logoPath = resolveAppxLogoFileFast(installLoc, meta.LogoRel)
	}

	entry := SoftwareEntry{
		ID:                "appx:" + c.fullName,
		DisplayName:       dispName,
		Version:           strings.TrimSpace(ver),
		Publisher:         publisher,
		InstallDate:       installDate,
		Source:            SourceAppX,
		Arch:              arch,
		Scope:             "user",
		InstallerKind:     InstallerAppX,
		InstallLocation:   installLoc,
		DisplayIcon:       logoPath,
		AppXLogoRel:       meta.LogoRel,
		PackageFullName:   c.fullName,
		PackageFamilyName: parsed.PackageFamilyName,
		IsSystemComponent: isSys,
	}
	if nonRemovable {
		entry.IsProtected = true
		entry.ProtectedReason = "protected_windows_nonremovable"
	} else if prot, reason := IsProtectedApp(entry); prot {
		entry.IsProtected = true
		entry.ProtectedReason = reason
	}
	return entry, true
}

// scanAppXPackagesViaPowerShell 仅作为注册表枚举不可用时的兜底回退路径。
func (w *windowsBackend) scanAppXPackagesViaPowerShell(ctx context.Context) ([]SoftwareEntry, error) {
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
		meta := parseAppxManifestMeta(it.InstallLocation)
		dispName := firstNonEmpty(meta.DisplayName, beautifyAppxName(it.Name))
		publisher := firstNonEmpty(meta.PublisherDisplayName, cleanAppxPublisher(it.Publisher))
		arch := normalizeAppxArch(string(it.Architecture))
		installDate := ""
		if it.InstallLocation != "" {
			if fi, err := os.Stat(it.InstallLocation); err == nil {
				installDate = fi.ModTime().Format("2006-01-02")
			}
		}

		sig := strings.TrimSpace(string(it.SignatureKind))
		isSys := it.IsFramework || it.NonRemovable || strings.EqualFold(sig, "System") || sig == "4"
		logoPath := ""
		if !isSys && meta.LogoRel != "" && it.InstallLocation != "" {
			logoPath = resolveAppxLogoFileFast(it.InstallLocation, meta.LogoRel)
		}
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
			AppXLogoRel:       meta.LogoRel,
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
	Identity struct {
		Name                  string `xml:"Name,attr"`
		Publisher             string `xml:"Publisher,attr"`
		Version               string `xml:"Version,attr"`
		ProcessorArchitecture string `xml:"ProcessorArchitecture,attr"`
		ResourceId            string `xml:"ResourceId,attr"`
	} `xml:"Identity"`
	Properties struct {
		DisplayName          string `xml:"DisplayName"`
		PublisherDisplayName string `xml:"PublisherDisplayName"`
		Logo                 string `xml:"Logo"`
		Framework            string `xml:"Framework"`
		ResourcePackage      string `xml:"ResourcePackage"`
	} `xml:"Properties"`
}

type appxManifestMeta struct {
	IdentityName         string
	IdentityPublisher    string
	IdentityVersion      string
	IdentityArch         string
	DisplayName          string
	PublisherDisplayName string
	LogoRel              string
	IsFramework          bool
	IsResourcePackage    bool
}

func parseAppxManifestMeta(installDir string) appxManifestMeta {
	installDir = strings.TrimSpace(installDir)
	if installDir == "" {
		return appxManifestMeta{}
	}
	raw, err := os.ReadFile(filepath.Join(installDir, "AppxManifest.xml"))
	if err != nil {
		return appxManifestMeta{}
	}
	return parseAppxManifestBytes(raw)
}

func parseAppxManifestBytes(raw []byte) appxManifestMeta {
	var m appxManifestXML
	if err := xml.Unmarshal(raw, &m); err != nil {
		return appxManifestMeta{}
	}
	meta := appxManifestMeta{
		IdentityName:      strings.TrimSpace(m.Identity.Name),
		IdentityPublisher: strings.TrimSpace(m.Identity.Publisher),
		IdentityVersion:   strings.TrimSpace(m.Identity.Version),
		IdentityArch:      strings.TrimSpace(m.Identity.ProcessorArchitecture),
		LogoRel:           strings.TrimSpace(m.Properties.Logo),
		IsFramework:       strings.EqualFold(strings.TrimSpace(m.Properties.Framework), "true"),
		IsResourcePackage: strings.EqualFold(strings.TrimSpace(m.Properties.ResourcePackage), "true"),
	}
	dn := strings.TrimSpace(m.Properties.DisplayName)
	if dn != "" && !strings.HasPrefix(strings.ToLower(dn), "ms-resource:") {
		meta.DisplayName = dn
	}
	pub := strings.TrimSpace(m.Properties.PublisherDisplayName)
	if pub != "" && !strings.HasPrefix(strings.ToLower(pub), "ms-resource:") {
		meta.PublisherDisplayName = pub
	}
	return meta
}

// ResolveAppXLogo 按需解析 AppX Logo 相对路径为真实磁盘图片路径（供 UI 懒加载系统/商店图标）。
func ResolveAppXLogo(installDir, relLogo string) string {
	installDir = strings.TrimSpace(installDir)
	relLogo = strings.TrimSpace(relLogo)
	if installDir == "" || relLogo == "" {
		return ""
	}
	return resolveAppxLogoFileFast(installDir, relLogo)
}

// resolveAppxLogoFileFast 最多 1 次 os.Stat + 1 次 os.ReadDir 解析 AppX Logo（替代 10 次串行 Stat + Glob）。
func resolveAppxLogoFileFast(installDir, relLogo string) string {
	full := filepath.Join(installDir, filepath.FromSlash(strings.ReplaceAll(relLogo, `\`, "/")))
	if fi, err := os.Stat(full); err == nil && !fi.IsDir() {
		return full
	}
	dir := filepath.Dir(full)
	fileName := filepath.Base(full)
	ext := filepath.Ext(fileName)
	base := strings.TrimSuffix(fileName, ext)
	if ext == "" {
		ext = ".png"
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		return ""
	}
	extLow := strings.ToLower(ext)
	prefixLow := strings.ToLower(base) + "."

	preferred := []string{
		strings.ToLower(base + ".scale-200" + ext),
		strings.ToLower(base + ".scale-150" + ext),
		strings.ToLower(base + ".scale-125" + ext),
		strings.ToLower(base + ".scale-100" + ext),
		strings.ToLower(base + ".targetsize-48" + ext),
		strings.ToLower(base + ".targetsize-32" + ext),
		strings.ToLower(base + ".targetsize-24" + ext),
		strings.ToLower(base + ".scale-400" + ext),
	}

	bestRank := len(preferred) + 2
	bestName := ""
	for _, de := range entries {
		if de.IsDir() {
			continue
		}
		name := de.Name()
		low := strings.ToLower(name)
		if !strings.HasPrefix(low, prefixLow) || !strings.HasSuffix(low, extLow) {
			continue
		}
		rank := len(preferred) + 1
		matchedPref := false
		for i, want := range preferred {
			if low == want {
				rank = i
				matchedPref = true
				break
			}
		}
		if !matchedPref && !strings.Contains(low, "contrast") {
			rank = len(preferred)
		}
		if rank < bestRank {
			bestRank = rank
			bestName = name
			if bestRank == 0 {
				break
			}
		}
	}
	if bestName == "" {
		return ""
	}
	return filepath.Join(dir, bestName)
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

var appXRegistryProbeFn = isAppXRegisteredViaRegistry

// IsEntryStillRegistered 检查软件条目在执行卸载后是否仍存在于注册表或 AppX 中。
func (w *windowsBackend) IsEntryStillRegistered(parent context.Context, entry SoftwareEntry) (bool, error) {
	if err := parent.Err(); err != nil {
		return false, err
	}
	if entry.Source == SourceAppX {
		pkg := strings.TrimSpace(entry.PackageFullName)
		if pkg == "" {
			return false, errors.New("cannot query AppX registration without package identity")
		}
		if registered, answered := appXRegistryProbeFn(pkg); answered {
			return registered, nil
		}
		return w.isAppXRegisteredViaPowerShell(parent, pkg)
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

func isAppXRegisteredViaRegistry(pkgFullName string) (registered bool, answered bool) {
	// 1. 优先直查当前用户权威 AppModel\Repository\Packages\<PackageFullName>
	if k, err := winreg.OpenKey(winreg.CURRENT_USER, appxUserRepoRegPath+`\`+pkgFullName, winreg.QUERY_VALUE); err == nil {
		_ = k.Close()
		return true, true
	}
	// 2. 补充检查 HKLM\...\AppxAllUserStore\<SID>\<PackageFullName>
	if sid := currentUserSIDString(); sid != "" {
		if k, err := winreg.OpenKey(winreg.LOCAL_MACHINE, appxAllUserStoreBasePath+`\`+sid+`\`+pkgFullName, winreg.QUERY_VALUE); err == nil {
			_ = k.Close()
			return true, true
		}
	}
	// 3. 校验父键 AppModel\Repository\Packages 可正常打开，确认“不存在”非权限/环境异常所致
	parentKey, err := winreg.OpenKey(winreg.CURRENT_USER, appxUserRepoRegPath, winreg.ENUMERATE_SUB_KEYS)
	if err != nil {
		return false, false
	}
	_ = parentKey.Close()
	return false, true
}

func (w *windowsBackend) isAppXRegisteredViaPowerShell(parent context.Context, pkgFullName string) (bool, error) {
	psExe := findPowerShellExe()
	if psExe == "" {
		return false, errors.New("cannot query AppX registration without PowerShell and package identity")
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	escaped := strings.ReplaceAll(pkgFullName, "'", "''")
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
