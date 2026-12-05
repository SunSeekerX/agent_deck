package softwaremgr

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var (
	msiGUIDRe       = regexp.MustCompile(`\{[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}\}`)
	innoUninsRe     = regexp.MustCompile(`(?i)unins\d{3}\.exe$`)
	nsisHintRe      = regexp.MustCompile(`(?i)(^|\\)(uninst|uninstall|uninstaller|un_a|au_)\.exe$`)
	installShieldRe = regexp.MustCompile(`(?i)(installshield installation information|isuninst\.exe|setup\.exe.*\s-uninst|idriver\.exe)`)
	trailingVerRe   = regexp.MustCompile(`(?i)\s+(v?\d+(\.\d+){1,3}|x64|x86|\(64-bit\)|\(32-bit\)|64-bit|32-bit)$`)
)

// DetectInstallerKind 根据注册表字段与卸载命令精准识别安装器框架（参考 BCUninstaller）。
func DetectInstallerKind(uninstallStr, quietStr, regSubKey, innoHint, bundleCachePath string, windowsInstaller bool, source SoftwareSource) InstallerKind {
	if source == SourceAppX {
		return InstallerAppX
	}
	uLow := strings.ToLower(strings.TrimSpace(uninstallStr))
	qLow := strings.ToLower(strings.TrimSpace(quietStr))
	combined := uLow + " " + qLow

	if windowsInstaller || strings.Contains(combined, "msiexec") {
		if msiGUIDRe.MatchString(uninstallStr) || msiGUIDRe.MatchString(quietStr) || msiGUIDRe.MatchString(regSubKey) {
			return InstallerMSI
		}
	}
	if strings.TrimSpace(innoHint) != "" || strings.Contains(strings.ToLower(regSubKey), "_is1") {
		return InstallerInno
	}
	exe, _ := SplitWindowsCommandLine(uninstallStr)
	if exe == "" {
		exe, _ = SplitWindowsCommandLine(quietStr)
	}
	exeLow := strings.ToLower(exe)
	if innoUninsRe.MatchString(exeLow) {
		return InstallerInno
	}
	if strings.TrimSpace(bundleCachePath) != "" || strings.Contains(exeLow, `\package cache\{`) {
		return InstallerWiXBurn
	}
	if strings.HasSuffix(exeLow, `\update.exe`) && strings.Contains(combined, "--uninstall") {
		return InstallerSquirrel
	}
	if installShieldRe.MatchString(combined) {
		return InstallerInstallShield
	}
	if nsisHintRe.MatchString(exeLow) || strings.Contains(qLow, " /s") {
		return InstallerNSIS
	}
	if strings.HasSuffix(exeLow, ".exe") || strings.HasSuffix(exeLow, ".cmd") || strings.HasSuffix(exeLow, ".bat") {
		return InstallerEXE
	}
	return InstallerUnknown
}

// SplitWindowsCommandLine 健壮拆分 Windows 卸载命令行，兼容带引号以及不带引号但路径含空格（如 C:\Program Files\...\unins000.exe /S）。
func SplitWindowsCommandLine(raw string) (exe string, args string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", ""
	}
	// 1. 首段被双引号包裹
	if s[0] == '"' {
		if end := strings.IndexByte(s[1:], '"'); end >= 0 {
			exe = ExpandWinEnvVars(strings.TrimSpace(s[1 : end+1]))
			args = strings.TrimSpace(s[end+2:])
			return exe, args
		}
		return ExpandWinEnvVars(strings.Trim(s, `"`)), ""
	}

	// 2. 尝试按常见 Windows 可执行后缀截断（兼容无引号且含空格的 Program Files 路径）
	low := strings.ToLower(s)
	exts := []string{".exe", ".msi", ".bat", ".cmd", ".com", ".ps1"}
	bestIdx := -1
	bestExtLen := 0
	for _, ext := range exts {
		offset := 0
		for {
			pos := strings.Index(low[offset:], ext)
			if pos < 0 {
				break
			}
			abs := offset + pos
			after := abs + len(ext)
			if after == len(s) || s[after] == ' ' || s[after] == '\t' {
				if bestIdx < 0 || abs < bestIdx {
					bestIdx = abs
					bestExtLen = len(ext)
				}
				break
			}
			offset = after
		}
	}
	if bestIdx >= 0 {
		cut := bestIdx + bestExtLen
		return ExpandWinEnvVars(strings.TrimSpace(s[:cut])), strings.TrimSpace(s[cut:])
	}

	// 3. 回退首个空白分隔
	if sp := strings.IndexAny(s, " \t"); sp > 0 {
		return ExpandWinEnvVars(strings.TrimSpace(s[:sp])), strings.TrimSpace(s[sp+1:])
	}
	return ExpandWinEnvVars(s), ""
}

// ExtractMSIGUID 从卸载命令或注册表子键提取标准 MSI ProductCode GUID。
func ExtractMSIGUID(candidates ...string) string {
	for _, c := range candidates {
		if m := msiGUIDRe.FindString(c); m != "" {
			return strings.ToUpper(m)
		}
	}
	return ""
}

// BuildUninstallPlan 针对给定软件与目标卸载模式生成可直接执行且可向用户预览的精准命令计划。
func BuildUninstallPlan(entry SoftwareEntry, mode UninstallMode) UninstallPlan {
	plan := UninstallPlan{
		Mode:              mode,
		RequiresElevation: entry.Scope == "machine" || entry.RegistryRoot == "HKLM",
	}

	if entry.IsProtected {
		plan.Supported = false
		plan.UnsupportedReason = firstNonEmpty(entry.ProtectedReason, "protected_system_component")
		return plan
	}

	// 1. 显式选择 WinGet 托管卸载（优先于来源判断，支持 Win32 与 Store AppX 均通过 WinGet 卸载）
	if mode == UninstallWinGet {
		id := strings.TrimSpace(entry.WingetID)
		if id == "" {
			plan.Supported = false
			plan.UnsupportedReason = "missing_winget_id"
			return plan
		}
		plan.Executable = "winget.exe"
		plan.Arguments = fmt.Sprintf(`uninstall --id "%s" --exact --disable-interactivity --accept-source-agreements`, id)
		plan.DisplayCommand = "winget " + plan.Arguments
		plan.QuietSupported = true
		plan.Supported = true
		return plan
	}

	// 2. Store / MSIX AppX 卸载
	if entry.Source == SourceAppX || mode == UninstallAppX || mode == UninstallAppXAllUser {
		pkg := strings.TrimSpace(entry.PackageFullName)
		if pkg == "" {
			plan.Supported = false
			plan.UnsupportedReason = "missing_package_full_name"
			return plan
		}
		escaped := strings.ReplaceAll(pkg, "'", "''")
		if mode == UninstallAppXAllUser {
			plan.RequiresElevation = true
			plan.Executable = "powershell.exe"
			plan.Arguments = fmt.Sprintf(`-NoProfile -NonInteractive -ExecutionPolicy Bypass -Command "Remove-AppxPackage -Package '%s' -AllUsers -ErrorAction Stop"`, escaped)
			plan.DisplayCommand = fmt.Sprintf(`Remove-AppxPackage -Package '%s' -AllUsers`, pkg)
		} else {
			plan.RequiresElevation = false
			plan.Executable = "powershell.exe"
			plan.Arguments = fmt.Sprintf(`-NoProfile -NonInteractive -ExecutionPolicy Bypass -Command "Remove-AppxPackage -Package '%s' -ErrorAction Stop"`, escaped)
			plan.DisplayCommand = fmt.Sprintf(`Remove-AppxPackage -Package '%s'`, pkg)
		}
		plan.QuietSupported = true
		plan.Supported = true
		return plan
	}

	// 3. 静默卸载模式
	if mode == UninstallQuiet {
		// 优先使用注册表官方声明的 QuietUninstallString
		if q := strings.TrimSpace(entry.QuietUninstallString); q != "" {
			exe, args := SplitWindowsCommandLine(q)
			if exe != "" {
				plan.Executable = exe
				plan.Arguments = args
				plan.DisplayCommand = formatDisplayCommand(exe, args)
				plan.QuietSupported = true
				plan.Supported = true
				return plan
			}
		}
		// 其次按安装器框架精准推导静默参数
		switch entry.InstallerKind {
		case InstallerMSI:
			guid := ExtractMSIGUID(entry.UninstallString, entry.QuietUninstallString, entry.RegistrySubKey)
			if guid != "" {
				plan.Executable = "msiexec.exe"
				plan.Arguments = fmt.Sprintf("/x %s /qn /norestart", guid)
				plan.DisplayCommand = "msiexec.exe " + plan.Arguments
				plan.QuietSupported = true
				plan.QuietInferred = true
				// 仅系统级或未知作用域 MSI 需提权；HKCU/user 级 MSI 必须保持在原用户上下文执行
				if entry.Scope != "user" && !strings.EqualFold(entry.RegistryRoot, "HKCU") {
					plan.RequiresElevation = true
				}
				plan.Supported = true
				return plan
			}
		case InstallerInno:
			if exe, args := SplitWindowsCommandLine(entry.UninstallString); exe != "" {
				extra := "/VERYSILENT /SUPPRESSMSGBOXES /NORESTART"
				if args != "" {
					args = args + " " + extra
				} else {
					args = extra
				}
				plan.Executable = exe
				plan.Arguments = args
				plan.DisplayCommand = formatDisplayCommand(exe, args)
				plan.QuietSupported = true
				plan.QuietInferred = true
				plan.Supported = true
				return plan
			}
		case InstallerNSIS:
			if exe, args := SplitWindowsCommandLine(entry.UninstallString); exe != "" {
				if !strings.Contains(" "+args+" ", " /S ") {
					if args != "" {
						args += " /S"
					} else {
						args = "/S"
					}
				}
				plan.Executable = exe
				plan.Arguments = args
				plan.DisplayCommand = formatDisplayCommand(exe, args)
				plan.QuietSupported = true
				plan.QuietInferred = true
				plan.Supported = true
				return plan
			}
		case InstallerWiXBurn:
			if exe, args := SplitWindowsCommandLine(entry.UninstallString); exe != "" {
				lowArgs := strings.ToLower(args)
				if !strings.Contains(lowArgs, "/uninstall") {
					args = strings.TrimSpace(args + " /uninstall")
				}
				if !strings.Contains(lowArgs, "/quiet") && !strings.Contains(lowArgs, "/passive") {
					args = strings.TrimSpace(args + " /quiet /norestart")
				}
				plan.Executable = exe
				plan.Arguments = args
				plan.DisplayCommand = formatDisplayCommand(exe, args)
				plan.QuietSupported = true
				plan.QuietInferred = true
				plan.Supported = true
				return plan
			}
		case InstallerSquirrel:
			if exe, args := SplitWindowsCommandLine(entry.UninstallString); exe != "" {
				lowArgs := strings.ToLower(args)
				if !strings.Contains(lowArgs, "--uninstall") {
					args = strings.TrimSpace(args + " --uninstall")
				}
				if !strings.Contains(lowArgs, " -s") && !strings.HasSuffix(lowArgs, "-s") {
					args = strings.TrimSpace(args + " -s")
				}
				plan.Executable = exe
				plan.Arguments = args
				plan.DisplayCommand = formatDisplayCommand(exe, args)
				plan.QuietSupported = true
				plan.QuietInferred = true
				plan.Supported = true
				return plan
			}
		}
		plan.Supported = false
		plan.UnsupportedReason = "quiet_uninstall_unavailable"
		return plan
	}

	// 4. 标准官方卸载模式
	raw := strings.TrimSpace(entry.UninstallString)
	if raw == "" {
		raw = strings.TrimSpace(entry.QuietUninstallString)
	}
	if entry.InstallerKind == InstallerMSI {
		if guid := ExtractMSIGUID(raw, entry.RegistrySubKey); guid != "" {
			plan.Executable = "msiexec.exe"
			plan.Arguments = fmt.Sprintf("/x %s", guid)
			plan.DisplayCommand = "msiexec.exe " + plan.Arguments
			if entry.Scope != "user" && !strings.EqualFold(entry.RegistryRoot, "HKCU") {
				plan.RequiresElevation = true
			}
			plan.QuietSupported = true
			plan.Supported = true
			return plan
		}
	}
	exe, args := SplitWindowsCommandLine(raw)
	if exe == "" {
		plan.Supported = false
		plan.UnsupportedReason = "missing_uninstall_command"
		return plan
	}
	plan.Executable = exe
	plan.Arguments = args
	plan.DisplayCommand = formatDisplayCommand(exe, args)
	plan.QuietSupported = SupportsQuietUninstall(entry)
	plan.Supported = true
	return plan
}

// SupportsQuietUninstall 判断该软件是否具备官方或可安全推导的静默卸载能力。
func SupportsQuietUninstall(entry SoftwareEntry) bool {
	if entry.IsProtected {
		return false
	}
	if entry.Source == SourceAppX && strings.TrimSpace(entry.PackageFullName) != "" {
		return true
	}
	if strings.TrimSpace(entry.QuietUninstallString) != "" {
		return true
	}
	switch entry.InstallerKind {
	case InstallerMSI, InstallerInno, InstallerNSIS, InstallerWiXBurn, InstallerSquirrel:
		return strings.TrimSpace(entry.UninstallString) != "" || ExtractMSIGUID(entry.RegistrySubKey) != ""
	}
	return false
}

// IsProtectedApp 判断软件是否属于核心受保护组件（避免误卸破坏商店、桌面壳层或 AgentDeck 自身）。
func IsProtectedApp(entry SoftwareEntry) (bool, string) {
	nameLow := strings.ToLower(strings.TrimSpace(entry.DisplayName))
	pkgLow := strings.ToLower(strings.TrimSpace(entry.PackageFullName))

	// AgentDeck 自身提醒防自杀（使用官方卸载器需先退出本程序）
	if nameLow == "agentdeck" || strings.HasPrefix(nameLow, "agentdeck ") {
		return true, "protected_self_app"
	}

	if entry.Source == SourceAppX {
		protectedPrefixes := []string{
			"microsoft.windowsstore",
			"microsoft.storepurchaseapp",
			"microsoft.desktopappinstaller",
			"microsoft.vclibs",
			"microsoft.ui.xaml",
			"microsoft.windowsappruntime",
			"microsoft.net.native",
			"microsoft.services.store.engagement",
			"microsoft.aad.brokerplugin",
			"microsoft.accountscontrol",
			"microsoft.creddialoghost",
			"microsoft.lockapp",
			"microsoft.secHealthUI",
			"microsoft.sechealthui",
			"microsoft.windows.shellexperiencehost",
			"microsoft.windows.startmenuexperiencehost",
			"microsoft.windows.search",
			"microsoft.windows.cloudexperiencehost",
			"microsoft.windows.contentdeliverymanager",
			"windows.immersivecontrolpanel",
			"windows.cbspreview",
			"microsoftwindows.client.",
		}
		for _, p := range protectedPrefixes {
			if strings.HasPrefix(pkgLow, strings.ToLower(p)) {
				return true, "protected_windows_core_appx"
			}
		}
	}

	return false, ""
}

// FormatInstallDate 将 Windows 卸载注册表常见安装日期统一格式化为 YYYY-MM-DD。
func FormatInstallDate(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) == 8 && isAllDigits(s) {
		return s[:4] + "-" + s[4:6] + "-" + s[6:8]
	}
	if len(s) == 10 && s[4] == '-' && s[7] == '-' {
		return s
	}
	if len(s) == 10 && s[4] == '/' && s[7] == '/' {
		return strings.ReplaceAll(s, "/", "-")
	}
	// MM/DD/YYYY 兼容
	if parts := strings.Split(s, "/"); len(parts) == 3 && len(parts[2]) == 4 {
		m, d, y := parts[0], parts[1], parts[2]
		if len(m) == 1 {
			m = "0" + m
		}
		if len(d) == 1 {
			d = "0" + d
		}
		if isAllDigits(y) && isAllDigits(m) && isAllDigits(d) {
			return y + "-" + m + "-" + d
		}
	}
	return ""
}

// ComputeSummary 统计全量软件报告 KPI 汇总数据。
func ComputeSummary(entries []SoftwareEntry) ScanSummary {
	var s ScanSummary
	s.TotalCount = len(entries)
	for _, e := range entries {
		s.TotalSizeBytes += maxInt64(0, e.SizeBytes)
		if e.IsSystemComponent || e.IsUpdate {
			s.SystemCount++
		} else {
			s.VisibleCount++
			s.VisibleSizeBytes += maxInt64(0, e.SizeBytes)
		}
		if e.Source == SourceAppX {
			s.AppXCount++
		} else {
			s.Win32Count++
		}
		if e.WingetID != "" {
			s.WinGetCount++
		}
		if e.IsOrphaned {
			s.OrphanCount++
		}
	}
	return s
}

// FilterAndSortEntries 对软件列表执行正交筛选与稳定排序（零原地破坏入参切片）。
func FilterAndSortEntries(entries []SoftwareEntry, crit FilterCriteria) []SoftwareEntry {
	q := strings.ToLower(strings.TrimSpace(crit.Query))
	out := make([]SoftwareEntry, 0, len(entries))
	for _, e := range entries {
		if !crit.ShowSystem && (e.IsSystemComponent || e.IsUpdate) && crit.SourceFilter != "orphan" {
			continue
		}
		switch crit.SourceFilter {
		case "win32":
			if e.Source == SourceAppX {
				continue
			}
		case "appx":
			if e.Source != SourceAppX {
				continue
			}
		case "winget":
			if e.WingetID == "" {
				continue
			}
		case "orphan":
			if !e.IsOrphaned {
				continue
			}
		}
		if q != "" {
			hay := strings.ToLower(e.DisplayName + " " + e.Publisher + " " + e.Version + " " + e.InstallLocation + " " + e.WingetID + " " + string(e.InstallerKind) + " " + e.PackageFullName)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, e)
	}

	field := crit.SortBy
	if field == "" {
		field = SortBySize
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		var less bool
		switch field {
		case SortByName:
			an, bn := strings.ToLower(a.DisplayName), strings.ToLower(b.DisplayName)
			if an != bn {
				less = an < bn
			} else {
				less = a.ID < b.ID
			}
		case SortByDate:
			if a.InstallDate != b.InstallDate {
				less = a.InstallDate < b.InstallDate
			} else {
				less = strings.ToLower(a.DisplayName) < strings.ToLower(b.DisplayName)
			}
		case SortByPublisher:
			ap, bp := strings.ToLower(a.Publisher), strings.ToLower(b.Publisher)
			if ap != bp {
				less = ap < bp
			} else {
				less = strings.ToLower(a.DisplayName) < strings.ToLower(b.DisplayName)
			}
		default: // SortBySize
			if a.SizeBytes != b.SizeBytes {
				less = a.SizeBytes < b.SizeBytes
			} else {
				less = strings.ToLower(a.DisplayName) < strings.ToLower(b.DisplayName)
			}
		}
		if crit.SortAsc {
			return less
		}
		// 名称与发布者默认升序时由调用方控 SortAsc；降序则取反（平局按名称升序稳定）
		if field == SortBySize && a.SizeBytes == b.SizeBytes {
			return strings.ToLower(a.DisplayName) < strings.ToLower(b.DisplayName)
		}
		if field == SortByDate && a.InstallDate == b.InstallDate {
			return strings.ToLower(a.DisplayName) < strings.ToLower(b.DisplayName)
		}
		return !less
	})
	return out
}

// MergeWinGetMatches 将最新 winget list 探测结果全量刷新回已装软件清单（同步刷新版本、可更新版本并清除过期关联）。
func MergeWinGetMatches(entries []SoftwareEntry, matches []WinGetMatch) int {
	if len(entries) == 0 {
		return 0
	}
	byExactName := make(map[string]WinGetMatch, len(matches))
	byCompact := make(map[string]WinGetMatch, len(matches))
	byPkgID := make(map[string]WinGetMatch, len(matches))
	for _, m := range matches {
		id := strings.TrimSpace(m.ID)
		if id == "" || strings.HasPrefix(strings.ToUpper(id), `ARP\`) || strings.HasPrefix(strings.ToUpper(id), `MSIX\`) {
			continue
		}
		if nl := strings.ToLower(strings.TrimSpace(m.Name)); nl != "" {
			byExactName[nl] = m
			if comp := compactAlnum(stripVersionSuffix(nl)); len(comp) >= 4 {
				if _, exists := byCompact[comp]; !exists {
					byCompact[comp] = m
				}
			}
		}
		byPkgID[strings.ToLower(id)] = m
	}

	matched := 0
	for i := range entries {
		e := &entries[i]
		prevID := strings.ToLower(strings.TrimSpace(e.WingetID))
		// 先清空旧关联，确保已升级或已移除的包版本与过期关联能够完整刷新
		e.WingetID = ""
		e.WingetVersion = ""
		e.WingetAvailable = ""

		if prevID != "" {
			if m, ok := byPkgID[prevID]; ok {
				applyWinGetMatch(e, m)
				matched++
				continue
			}
		}
		nl := strings.ToLower(strings.TrimSpace(e.DisplayName))
		if m, ok := byExactName[nl]; ok {
			applyWinGetMatch(e, m)
			matched++
			continue
		}
		short := strings.TrimSpace(stripVersionSuffix(nl))
		if short != "" {
			if m, ok := byExactName[short]; ok {
				applyWinGetMatch(e, m)
				matched++
				continue
			}
		}
		if e.PackageFamilyName != "" {
			if m, ok := byPkgID[strings.ToLower(e.PackageFamilyName)]; ok {
				applyWinGetMatch(e, m)
				matched++
				continue
			}
		}
		if comp := compactAlnum(short); len(comp) >= 5 {
			if m, ok := byCompact[comp]; ok {
				applyWinGetMatch(e, m)
				matched++
			}
		}
	}
	return matched
}

func applyWinGetMatch(e *SoftwareEntry, m WinGetMatch) {
	e.WingetID = strings.TrimSpace(m.ID)
	e.WingetVersion = strings.TrimSpace(m.Version)
	e.WingetAvailable = strings.TrimSpace(m.Available)
}

// ExportEntries 将软件清单序列化为 CSV（含 UTF-8 BOM）、JSON 或 Markdown 表格。
func ExportEntries(entries []SoftwareEntry, format ExportFormat) ([]byte, error) {
	switch format {
	case ExportJSON:
		return json.MarshalIndent(entries, "", "  ")
	case ExportMarkdown:
		var b strings.Builder
		b.WriteString("| Name | Version | Publisher | Source | Installer | Size | Install Date | Winget ID | Location |\n")
		b.WriteString("| --- | --- | --- | --- | --- | ---: | --- | --- | --- |\n")
		for _, e := range entries {
			b.WriteString(fmt.Sprintf("| %s | %s | %s | %s | %s | %s | %s | %s | %s |\n",
				escMD(e.DisplayName),
				escMD(e.Version),
				escMD(e.Publisher),
				escMD(string(e.Source)),
				escMD(string(e.InstallerKind)),
				FormatBytes(e.SizeBytes),
				escMD(e.InstallDate),
				escMD(e.WingetID),
				escMD(e.InstallLocation),
			))
		}
		return []byte(b.String()), nil
	default: // ExportCSV
		var buf bytes.Buffer
		buf.Write([]byte{0xEF, 0xBB, 0xBF}) // UTF-8 BOM 防止 Windows Excel 打开乱码
		w := csv.NewWriter(&buf)
		_ = w.Write([]string{"Name", "Version", "Publisher", "Source", "Arch", "Scope", "Installer", "SizeBytes", "Size", "InstallDate", "WingetID", "InstallLocation", "UninstallString", "RegistryPath"})
		for _, e := range entries {
			_ = w.Write([]string{
				e.DisplayName,
				e.Version,
				e.Publisher,
				string(e.Source),
				e.Arch,
				e.Scope,
				string(e.InstallerKind),
				fmt.Sprintf("%d", e.SizeBytes),
				FormatBytes(e.SizeBytes),
				e.InstallDate,
				e.WingetID,
				e.InstallLocation,
				e.UninstallString,
				e.FullRegistryPath(),
			})
		}
		w.Flush()
		return buf.Bytes(), w.Error()
	}
}

// FormatBytes 将字节体积格式化为人类可读字符串（0 时返回 "-"）。
func FormatBytes(n int64) string {
	if n <= 0 {
		return "-"
	}
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case n >= gb:
		return fmt.Sprintf("%.2f GB", float64(n)/float64(gb))
	case n >= mb:
		return fmt.Sprintf("%.1f MB", float64(n)/float64(mb))
	case n >= kb:
		return fmt.Sprintf("%.0f KB", float64(n)/float64(kb))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func formatDisplayCommand(exe, args string) string {
	exe = strings.TrimSpace(exe)
	args = strings.TrimSpace(args)
	if strings.Contains(exe, " ") && !strings.HasPrefix(exe, `"`) {
		exe = `"` + exe + `"`
	}
	if args == "" {
		return exe
	}
	return exe + " " + args
}

func stripVersionSuffix(s string) string {
	cur := strings.TrimSpace(s)
	for {
		next := strings.TrimSpace(trailingVerRe.ReplaceAllString(cur, ""))
		if next == cur || next == "" {
			return cur
		}
		cur = next
	}
}

func compactAlnum(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func escMD(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.ReplaceAll(s, "|", `\|`)
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// NormalizeCleanWinPath 规范化 Windows 路径用于安全比较（小写、去引号与尾部斜杠）。
func NormalizeCleanWinPath(p string) string {
	p = strings.Trim(strings.TrimSpace(p), `"`)
	if p == "" {
		return ""
	}
	p = strings.ReplaceAll(p, "/", `\`)
	cleaned := filepath.Clean(p)
	return strings.ToLower(strings.TrimRight(cleaned, `\`))
}

var winEnvVarRe = regexp.MustCompile(`%([A-Za-z0-9_()]+)%`)

// ExpandWinEnvVars 展开路径或命令行中的 Windows %VAR% 环境变量引用。
func ExpandWinEnvVars(s string) string {
	return ExpandWinEnvVarsWith(s, os.Getenv)
}

// ExpandWinEnvVarsWith 使用指定环境查询函数展开 Windows %VAR% 占位符（兼容大小写无关匹配）。
func ExpandWinEnvVarsWith(s string, lookup func(string) string) string {
	if !strings.Contains(s, "%") || lookup == nil {
		return s
	}
	return winEnvVarRe.ReplaceAllStringFunc(s, func(tok string) string {
		name := tok[1 : len(tok)-1]
		if v := lookup(name); v != "" {
			return v
		}
		if v := lookup(strings.ToUpper(name)); v != "" {
			return v
		}
		return tok
	})
}

// ParseWinGetListOutput 解析 winget list 标准定宽表格输出：
// 优先按表头显示列宽（兼容 CJK 宽字符）精准切分 Name 与尾列，解决长名称填满列宽仅 1 空格分隔、长 ID 粘连版本以及 "< 2.0" 版本号等边界情况。
func ParseWinGetListOutput(raw string) []WinGetMatch {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	sepIdx := -1
	for i, line := range lines {
		tr := strings.TrimSpace(line)
		if len(tr) >= 10 && strings.Count(tr, "-") == len(tr) {
			sepIdx = i
			break
		}
	}
	if sepIdx <= 0 {
		return nil
	}

	headerLine := lines[sepIdx-1]
	colStarts := detectTableColumnStarts(headerLine)

	var out []WinGetMatch
	for _, line := range lines[sepIdx+1:] {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "-") {
			continue
		}

		var name string
		var tailStr string
		if len(colStarts) >= 3 && colStarts[1] > 0 {
			name, tailStr = splitWinGetNameAndTail(line, colStarts[1])
		} else {
			cols := splitMultiSpaceCols(strings.TrimSpace(line))
			if len(cols) >= 2 {
				name = cols[0]
				tailStr = strings.Join(cols[1:], " ")
			}
		}
		name = strings.TrimSpace(name)
		fields := tokenizeWinGetTail(tailStr)
		if name == "" || len(fields) < 2 {
			continue
		}

		m := WinGetMatch{
			Name:    name,
			ID:      fields[0],
			Version: fields[1],
		}
		if len(fields) == 3 {
			if looksLikeWinGetSource(fields[2]) {
				m.Source = fields[2]
			} else {
				m.Available = fields[2]
			}
		} else if len(fields) >= 4 {
			m.Available = fields[2]
			m.Source = fields[3]
		}
		if m.ID != "" {
			out = append(out, m)
		}
	}
	return out
}

// detectTableColumnStarts 从 winget 表头行提取各列起始显示宽度位置（支持英文/中文/宽字符表头）。
func detectTableColumnStarts(header string) []int {
	var starts []int
	col := 0
	inWord := false
	for _, r := range header {
		w := runeDisplayWidth(r)
		if r == ' ' || r == '\t' {
			inWord = false
		} else if !inWord {
			starts = append(starts, col)
			inWord = true
		}
		col += w
	}
	return starts
}

// splitWinGetNameAndTail 按表头 Id 列起始显示宽度切分 Name 与后续无空格尾列；
// 若 Name 因超宽略微越过 idColStart，自动向前/向后对齐至空白分隔处确保不把 ID 截断或并入 Name。
func splitWinGetNameAndTail(line string, idColStart int) (string, string) {
	runes := []rune(line)
	widths := make([]int, len(runes)+1)
	for i, r := range runes {
		widths[i+1] = widths[i] + runeDisplayWidth(r)
	}
	// 找到首个显示宽度 >= idColStart 的字符索引
	cut := len(runes)
	for i := 0; i < len(runes); i++ {
		if widths[i] >= idColStart {
			cut = i
			break
		}
	}
	if cut >= len(runes) {
		cols := splitMultiSpaceCols(strings.TrimSpace(line))
		if len(cols) >= 2 {
			return cols[0], strings.Join(cols[1:], " ")
		}
		return strings.TrimSpace(line), ""
	}
	// 若切点正好落在一个非空白单词中间，向后或向前对齐到空白边界：
	// 优先检查向左退到空格后剩余尾列是否至少包含 [ID, Version]（>=2 个 token）
	if cut > 0 && runes[cut] != ' ' && runes[cut-1] != ' ' {
		left := cut
		for left > 0 && runes[left-1] != ' ' {
			left--
		}
		right := cut
		for right < len(runes) && runes[right] != ' ' {
			right++
		}
		// 若向右推进后尾列不足 2 个 token（说明 cut 落在 ID 词中间而非 Name 末尾），则退回 left
		if len(tokenizeWinGetTail(string(runes[right:]))) >= 2 {
			cut = right
		} else if left > 0 {
			cut = left
		}
	}
	return strings.TrimSpace(string(runes[:cut])), strings.TrimSpace(string(runes[cut:]))
}

func tokenizeWinGetTail(tail string) []string {
	rawFields := strings.Fields(strings.TrimSpace(tail))
	if len(rawFields) == 0 {
		return nil
	}
	fields := make([]string, 0, len(rawFields))
	for i := 0; i < len(rawFields); i++ {
		if (rawFields[i] == "<" || rawFields[i] == ">") && i+1 < len(rawFields) {
			fields = append(fields, rawFields[i]+" "+rawFields[i+1])
			i++
			continue
		}
		fields = append(fields, rawFields[i])
	}
	return fields
}

func runeDisplayWidth(r rune) int {
	if r >= 0x1100 && (r <= 0x115F || r == 0x2329 || r == 0x232A ||
		(r >= 0x2E80 && r <= 0xA4CF && r != 0x303F) ||
		(r >= 0xAC00 && r <= 0xD7A3) ||
		(r >= 0xF900 && r <= 0xFAFF) ||
		(r >= 0xFE10 && r <= 0xFE19) ||
		(r >= 0xFE30 && r <= 0xFE6F) ||
		(r >= 0xFF00 && r <= 0xFF60) ||
		(r >= 0xFFE0 && r <= 0xFFE6) ||
		(r >= 0x20000 && r <= 0x2FFFD) ||
		(r >= 0x30000 && r <= 0x3FFFD)) {
		return 2
	}
	return 1
}

func splitMultiSpaceCols(line string) []string {
	var cols []string
	var cur strings.Builder
	spaces := 0
	for _, r := range line {
		if r == ' ' || r == '\t' {
			spaces++
			continue
		}
		if spaces >= 2 && cur.Len() > 0 {
			cols = append(cols, strings.TrimSpace(cur.String()))
			cur.Reset()
		} else if spaces == 1 && cur.Len() > 0 {
			cur.WriteByte(' ')
		}
		spaces = 0
		cur.WriteRune(r)
	}
	if cur.Len() > 0 {
		cols = append(cols, strings.TrimSpace(cur.String()))
	}
	return cols
}

func looksLikeWinGetSource(s string) bool {
	low := strings.ToLower(strings.TrimSpace(s))
	return low == "winget" || low == "msstore" || low == "arp"
}
