package envmgr

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"agent_deck/internal/core/config"
	"agent_deck/internal/kit/i18n"
)

// WSLConfig 描述 %USERPROFILE%\.wslconfig 中 [wsl2] 核心治理配置项
type WSLConfig struct {
	Memory            string `json:"memory"`            // 例: "8GB", "4096MB"
	Processors        string `json:"processors"`        // 例: "4", "8"
	Swap              string `json:"swap"`              // 例: "4GB", "0"
	NetworkingMode    string `json:"networkingMode"`    // "" | "nat" | "mirrored"
	AutoMemoryReclaim string `json:"autoMemoryReclaim"` // "" | "gradual" | "dropcache" | "disabled"
	SparseVHD         string `json:"sparseVhd"`         // "" | "true" | "false"
	DNSTunneling      string `json:"dnsTunneling"`      // "" | "true" | "false"
	ConfigPath        string `json:"configPath"`
	Exists            bool   `json:"exists"`
	Raw               string `json:"raw,omitempty"`
}

// WSLDistroRuntime 描述单个 WSL 发行版的实时运行态与 VHDX 磁盘体积
type WSLDistroRuntime struct {
	Name          string `json:"name"`
	State         string `json:"state"` // Running | Stopped | ...
	Version       int    `json:"version"`
	IsDefault     bool   `json:"isDefault"`
	BasePath      string `json:"basePath,omitempty"`
	VHDXPath      string `json:"vhdxPath,omitempty"`
	VHDXSizeBytes int64  `json:"vhdxSizeBytes"`
	VHDXExists    bool   `json:"vhdxExists"`
}

// WSLMigratePlan 汇总安全迁移 WSL 发行版到目标目录的步骤与完整命令
type WSLMigratePlan struct {
	Distro        string   `json:"distro"`
	TargetDir     string   `json:"targetDir"`
	ExportTarPath string   `json:"exportTarPath"`
	Steps         []string `json:"steps"`
	Command       string   `json:"command"`
}

// DefaultWSLConfigPath 返回宿主机默认的 .wslconfig 文件路径（%USERPROFILE%\.wslconfig）
func DefaultWSLConfigPath() string {
	if runtime.GOOS == "windows" {
		if up := strings.TrimSpace(os.Getenv("USERPROFILE")); up != "" {
			return filepath.Join(up, ".wslconfig")
		}
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(home, ".wslconfig")
	}
	return ".wslconfig"
}

// LoadWSLConfig 读取并解析指定 .wslconfig 文件（文件不存在时返回空默认值与 Exists=false）
func LoadWSLConfig(path string) (WSLConfig, error) {
	p := strings.TrimSpace(path)
	if p == "" {
		p = DefaultWSLConfigPath()
	}
	rawBytes, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return WSLConfig{
				ConfigPath: p,
				Exists:     false,
			}, nil
		}
		return WSLConfig{ConfigPath: p}, err
	}
	raw := stripUTF8BOM(string(rawBytes))
	cfg := ParseWSLConfig(raw)
	cfg.ConfigPath = p
	cfg.Exists = true
	cfg.Raw = raw
	return cfg, nil
}

// ParseWSLConfig 解析 .wslconfig 文本，提取 [wsl2] 核心字段（兼容 [experimental] 回退读取）
func ParseWSLConfig(raw string) WSLConfig {
	raw = stripUTF8BOM(raw)
	cfg := WSLConfig{Raw: raw}
	section := ""
	expAutoReclaim := ""
	expSparseVHD := ""

	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") {
			continue
		}
		if strings.HasPrefix(trimmed, "[") && strings.Contains(trimmed, "]") {
			endIdx := strings.Index(trimmed, "]")
			section = strings.ToLower(strings.TrimSpace(trimmed[1:endIdx]))
			continue
		}
		k, v, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		val := strings.TrimSpace(stripINIInlineComment(v))
		switch section {
		case "wsl2":
			switch key {
			case "memory":
				cfg.Memory = val
			case "processors":
				cfg.Processors = val
			case "swap":
				cfg.Swap = val
			case "networkingmode":
				cfg.NetworkingMode = strings.ToLower(val)
			case "automemoryreclaim":
				cfg.AutoMemoryReclaim = strings.ToLower(val)
			case "sparsevhd":
				cfg.SparseVHD = strings.ToLower(val)
			case "dnstunneling":
				cfg.DNSTunneling = strings.ToLower(val)
			}
		case "experimental":
			switch key {
			case "automemoryreclaim":
				expAutoReclaim = strings.ToLower(val)
			case "sparsevhd":
				expSparseVHD = strings.ToLower(val)
			}
		}
	}
	if cfg.AutoMemoryReclaim == "" && expAutoReclaim != "" {
		cfg.AutoMemoryReclaim = expAutoReclaim
	}
	if cfg.SparseVHD == "" && expSparseVHD != "" {
		cfg.SparseVHD = expSparseVHD
	}
	return cfg
}

// ValidateWSLConfig 在写入 .wslconfig 前严格校验全部字段格式，防止写入损坏配置或换行注入
func ValidateWSLConfig(cfg WSLConfig) error {
	checkNoControl := func(field, v string) error {
		if strings.ContainsAny(v, "\r\n\x00") {
			return i18n.NewError("t_err_wsl_cfg_invalid_val", "Invalid value for {field}: {val}", i18n.Args{"field": field, "val": v}, nil)
		}
		return nil
	}
	if mem := strings.TrimSpace(cfg.Memory); mem != "" {
		if err := checkNoControl("memory", mem); err != nil {
			return err
		}
		if !isValidWSLSizeValue(mem) {
			return i18n.NewError("t_err_wsl_cfg_invalid_size", "Invalid size value for {field} (expected e.g. 8GB, 4096MB, or 0): {val}", i18n.Args{"field": "memory", "val": mem}, nil)
		}
	}
	if sw := strings.TrimSpace(cfg.Swap); sw != "" {
		if err := checkNoControl("swap", sw); err != nil {
			return err
		}
		if !isValidWSLSizeValue(sw) {
			return i18n.NewError("t_err_wsl_cfg_invalid_size", "Invalid size value for {field} (expected e.g. 8GB, 4096MB, or 0): {val}", i18n.Args{"field": "swap", "val": sw}, nil)
		}
	}
	if proc := strings.TrimSpace(cfg.Processors); proc != "" {
		if err := checkNoControl("processors", proc); err != nil {
			return err
		}
		n, err := strconv.Atoi(proc)
		if err != nil || n <= 0 || n > 1024 {
			return i18n.NewError("t_err_wsl_cfg_invalid_processors", "Processors must be a positive integer (1-1024): {val}", i18n.Args{"val": proc}, nil)
		}
	}
	switch strings.ToLower(strings.TrimSpace(cfg.NetworkingMode)) {
	case "", "nat", "mirrored":
	default:
		return i18n.NewError("t_err_wsl_cfg_invalid_val", "Invalid value for {field}: {val}", i18n.Args{"field": "networkingMode", "val": cfg.NetworkingMode}, nil)
	}
	switch strings.ToLower(strings.TrimSpace(cfg.AutoMemoryReclaim)) {
	case "", "gradual", "dropcache", "disabled":
	default:
		return i18n.NewError("t_err_wsl_cfg_invalid_val", "Invalid value for {field}: {val}", i18n.Args{"field": "autoMemoryReclaim", "val": cfg.AutoMemoryReclaim}, nil)
	}
	switch strings.ToLower(strings.TrimSpace(cfg.SparseVHD)) {
	case "", "true", "false":
	default:
		return i18n.NewError("t_err_wsl_cfg_invalid_val", "Invalid value for {field}: {val}", i18n.Args{"field": "sparseVhd", "val": cfg.SparseVHD}, nil)
	}
	switch strings.ToLower(strings.TrimSpace(cfg.DNSTunneling)) {
	case "", "true", "false":
	default:
		return i18n.NewError("t_err_wsl_cfg_invalid_val", "Invalid value for {field}: {val}", i18n.Args{"field": "dnsTunneling", "val": cfg.DNSTunneling}, nil)
	}
	return nil
}

func isValidWSLSizeValue(v string) bool {
	s := strings.ToUpper(strings.TrimSpace(v))
	if s == "0" {
		return true
	}
	for _, suf := range []string{"TB", "GB", "MB", "KB", "B"} {
		if strings.HasSuffix(s, suf) {
			numPart := strings.TrimSpace(strings.TrimSuffix(s, suf))
			if numPart == "" {
				return false
			}
			n, err := strconv.ParseInt(numPart, 10, 64)
			return err == nil && n >= 0
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return err == nil && n >= 0
}

type wslPatchKey struct {
	canonical string
	lower     string
	value     string
}

// PatchWSLConfigText 保注释修补 .wslconfig 文本：
// 完整保留注释、空行、其他 [section] 与未托管键，仅精确更新或插入 [wsl2] 下受管字段。
func PatchWSLConfigText(raw string, cfg WSLConfig) string {
	raw = stripUTF8BOM(raw)
	eol := "\n"
	if strings.Contains(raw, "\r\n") {
		eol = "\r\n"
	} else if runtime.GOOS == "windows" && raw == "" {
		eol = "\r\n"
	}

	desired := []wslPatchKey{
		{canonical: "memory", lower: "memory", value: strings.TrimSpace(cfg.Memory)},
		{canonical: "processors", lower: "processors", value: strings.TrimSpace(cfg.Processors)},
		{canonical: "swap", lower: "swap", value: strings.TrimSpace(cfg.Swap)},
		{canonical: "networkingMode", lower: "networkingmode", value: strings.ToLower(strings.TrimSpace(cfg.NetworkingMode))},
		{canonical: "autoMemoryReclaim", lower: "automemoryreclaim", value: strings.ToLower(strings.TrimSpace(cfg.AutoMemoryReclaim))},
		{canonical: "sparseVhd", lower: "sparsevhd", value: strings.ToLower(strings.TrimSpace(cfg.SparseVHD))},
		{canonical: "dnsTunneling", lower: "dnstunneling", value: strings.ToLower(strings.TrimSpace(cfg.DNSTunneling))},
	}
	desiredMap := make(map[string]wslPatchKey, len(desired))
	for _, dk := range desired {
		desiredMap[dk.lower] = dk
	}

	norm := strings.ReplaceAll(raw, "\r\n", "\n")
	var srcLines []string
	if norm != "" {
		srcLines = strings.Split(strings.TrimSuffix(norm, "\n"), "\n")
	}

	out := make([]string, 0, len(srcLines)+len(desired)+2)
	seenInWSL2 := make(map[string]bool, len(desired))
	hasWSL2Section := false
	inWSL2 := false
	wsl2InsertIdx := -1

	flushMissing := func() []string {
		var add []string
		for _, dk := range desired {
			if dk.value != "" && !seenInWSL2[dk.lower] {
				add = append(add, dk.canonical+"="+dk.value)
				seenInWSL2[dk.lower] = true
			}
		}
		return add
	}

	for _, line := range srcLines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") && strings.Contains(trimmed, "]") {
			endIdx := strings.Index(trimmed, "]")
			secName := strings.ToLower(strings.TrimSpace(trimmed[1:endIdx]))
			if inWSL2 {
				// 离开 [wsl2] 前记住插入点（位于末尾空行之前）
				wsl2InsertIdx = len(out)
				for wsl2InsertIdx > 0 && strings.TrimSpace(out[wsl2InsertIdx-1]) == "" {
					wsl2InsertIdx--
				}
				missing := flushMissing()
				if len(missing) > 0 {
					tail := append([]string(nil), out[wsl2InsertIdx:]...)
					out = append(out[:wsl2InsertIdx], missing...)
					out = append(out, tail...)
				}
			}
			inWSL2 = secName == "wsl2"
			if inWSL2 {
				hasWSL2Section = true
			}
			out = append(out, line)
			continue
		}

		if inWSL2 && trimmed != "" && !strings.HasPrefix(trimmed, "#") && !strings.HasPrefix(trimmed, ";") {
			if k, v, ok := strings.Cut(line, "="); ok {
				keyLower := strings.ToLower(strings.TrimSpace(k))
				if dk, managed := desiredMap[keyLower]; managed {
					if seenInWSL2[keyLower] {
						// 去除重复定义键
						continue
					}
					seenInWSL2[keyLower] = true
					if dk.value == "" {
						// 清空该字段，交由 WSL 使用默认策略
						continue
					}
					// 保留行前缩进与行尾注释
					leadSpace := k[:len(k)-len(strings.TrimLeft(k, " \t"))]
					inlineComment := extractINIInlineComment(v)
					patched := leadSpace + dk.canonical + "=" + dk.value
					if inlineComment != "" {
						patched += " " + inlineComment
					}
					out = append(out, patched)
					continue
				}
			}
		}

		out = append(out, line)
	}

	if inWSL2 {
		insertAt := len(out)
		for insertAt > 0 && strings.TrimSpace(out[insertAt-1]) == "" {
			insertAt--
		}
		missing := flushMissing()
		if len(missing) > 0 {
			tail := append([]string(nil), out[insertAt:]...)
			out = append(out[:insertAt], missing...)
			out = append(out, tail...)
		}
	} else if !hasWSL2Section {
		missing := flushMissing()
		if len(missing) > 0 {
			if len(out) > 0 && strings.TrimSpace(out[len(out)-1]) != "" {
				out = append(out, "")
			}
			out = append(out, "[wsl2]")
			out = append(out, missing...)
		}
	}

	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, eol) + eol
}

// SaveWSLConfig 经格式校验 -> appcfg.CreateSnapshot 备份 -> AtomicWriteFile 原子写入 .wslconfig
func SaveWSLConfig(path string, cfg WSLConfig, snapDir string, maxKeep int) (appcfg.SnapshotMeta, error) {
	if err := ValidateWSLConfig(cfg); err != nil {
		return appcfg.SnapshotMeta{}, err
	}
	p := strings.TrimSpace(path)
	if p == "" {
		p = DefaultWSLConfigPath()
	}
	if maxKeep <= 0 {
		maxKeep = 20
	}

	var existingRaw string
	if rawBytes, err := os.ReadFile(p); err == nil {
		existingRaw = string(rawBytes)
	} else if !os.IsNotExist(err) {
		return appcfg.SnapshotMeta{}, err
	}

	snapMeta, err := appcfg.CreateSnapshot(snapDir, "wsl_config", p, maxKeep)
	if err != nil {
		return appcfg.SnapshotMeta{}, err
	}

	patched := PatchWSLConfigText(existingRaw, cfg)
	if err := appcfg.AtomicWriteFile(p, []byte(patched), 0o600); err != nil {
		return snapMeta, err
	}
	return snapMeta, nil
}

// ListWSLDistroRuntime 探测本机各 WSL 发行版运行状态（Running/Stopped）、版本、安装路径与 ext4.vhdx 物理体积
func ListWSLDistroRuntime(ctx context.Context) ([]WSLDistroRuntime, error) {
	if runtime.GOOS != "windows" {
		return nil, nil
	}
	out, err := runCmdHiddenCross(ctx, 6*time.Second, "wsl.exe", "-l", "-v")
	if err != nil && strings.TrimSpace(out) == "" {
		return nil, err
	}
	distros := ParseWSLListVerbose([]byte(out))
	if len(distros) == 0 {
		return nil, nil
	}

	regOut, regErr := runCmdHiddenCross(ctx, 5*time.Second, "reg.exe", "query", `HKCU\Software\Microsoft\Windows\CurrentVersion\Lxss`, "/s")
	if regErr == nil && strings.TrimSpace(regOut) != "" {
		basePaths := ParseLxssBasePaths(regOut)
		for i := range distros {
			bp := basePaths[strings.ToLower(distros[i].Name)]
			if bp == "" {
				continue
			}
			distros[i].BasePath = bp
			vhdx := filepath.Join(bp, "ext4.vhdx")
			if info, serr := os.Stat(vhdx); serr == nil && !info.IsDir() {
				distros[i].VHDXPath = vhdx
				distros[i].VHDXSizeBytes = info.Size()
				distros[i].VHDXExists = true
			}
		}
	}
	return distros, nil
}

// ParseWSLListVerbose 解析 `wsl.exe -l -v` 的原始字节输出（自动兼容 UTF-16LE / UTF-8）
func ParseWSLListVerbose(raw []byte) []WSLDistroRuntime {
	text := decodeWSLOutputBytes(raw)
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	out := make([]WSLDistroRuntime, 0, len(lines))
	headerSkipped := false
	for _, line := range lines {
		clean := strings.TrimSpace(line)
		if clean == "" {
			continue
		}
		isDef := false
		if strings.HasPrefix(clean, "*") {
			isDef = true
			clean = strings.TrimSpace(strings.TrimPrefix(clean, "*"))
		}
		fields := strings.Fields(clean)
		if len(fields) < 3 {
			continue
		}
		verStr := fields[len(fields)-1]
		ver, err := strconv.Atoi(verStr)
		if err != nil {
			// 表头行如 "NAME STATE VERSION"
			if !headerSkipped {
				headerSkipped = true
				continue
			}
			continue
		}
		state := fields[len(fields)-2]
		name := strings.Join(fields[:len(fields)-2], " ")
		if name == "" {
			continue
		}
		out = append(out, WSLDistroRuntime{
			Name:      name,
			State:     state,
			Version:   ver,
			IsDefault: isDef,
		})
	}
	return out
}

// ParseLxssBasePaths 解析 `reg.exe query HKCU\Software\Microsoft\Windows\CurrentVersion\Lxss /s` 输出
// 返回 map[lowercase(DistributionName)]BasePath
func ParseLxssBasePaths(regOutput string) map[string]string {
	result := map[string]string{}
	var curName, curBase string
	flush := func() {
		if curName != "" && curBase != "" {
			cleaned := strings.TrimPrefix(strings.TrimSpace(curBase), `\\?\`)
			result[strings.ToLower(strings.TrimSpace(curName))] = cleaned
		}
		curName = ""
		curBase = ""
	}
	for _, rawLine := range strings.Split(strings.ReplaceAll(regOutput, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if strings.HasPrefix(strings.ToUpper(line), "HKEY_") {
			flush()
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		valName := fields[0]
		regType := fields[1]
		idx := strings.Index(line, regType)
		if idx < 0 {
			continue
		}
		val := strings.TrimSpace(line[idx+len(regType):])
		switch strings.ToLower(valName) {
		case "distributionname":
			curName = val
		case "basepath":
			curBase = val
		}
	}
	flush()
	return result
}

// BuildWSLShutdownCmd 生成安全关闭全部 WSL2 实例的标准命令
func BuildWSLShutdownCmd() string {
	return "wsl.exe --shutdown"
}

// ValidateWSLDistroName 严格校验 WSL 发行版名称，阻断命令行元字符注入
func ValidateWSLDistroName(distro string) (string, error) {
	d := strings.TrimSpace(distro)
	if d == "" {
		return "", i18n.NewError("t_err_wsl_distro_empty", "WSL distribution name cannot be empty", nil, nil)
	}
	for _, r := range d {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
			r == '-' || r == '_' || r == '.'
		if !ok {
			return "", i18n.NewError("t_err_wsl_distro_invalid", "Invalid WSL distribution name: {name}", i18n.Args{"name": d}, nil)
		}
	}
	return d, nil
}

func validateWSLWindowsPathArg(p string) (string, error) {
	cleaned := strings.TrimSpace(p)
	if cleaned == "" {
		return "", i18n.NewError("t_err_wsl_path_empty", "Target path cannot be empty", nil, nil)
	}
	if strings.ContainsAny(cleaned, "\r\n\x00\"'`$;|&<>") {
		return "", i18n.NewError("t_err_wsl_path_unsafe", "Target path contains unsupported shell characters: {path}", i18n.Args{"path": cleaned}, nil)
	}
	return cleaned, nil
}

// BuildWSLExportCmd 生成将指定 WSL 发行版安全导出为 .tar 备份包的命令（供内置终端透明执行）
func BuildWSLExportCmd(distro, tarPath string) string {
	d, err := ValidateWSLDistroName(distro)
	if err != nil {
		return ""
	}
	tp, err := validateWSLWindowsPathArg(tarPath)
	if err != nil {
		return ""
	}
	if !strings.HasSuffix(strings.ToLower(tp), ".tar") {
		tp += ".tar"
	}
	return fmt.Sprintf(`wsl.exe --export "%s" "%s"`, d, tp)
}

// BuildWSLMigratePlan 生成「校验发行版存在 -> 停止 -> 生成唯一归档路径 -> 导出备份 -> 校验包非空 -> 注销旧实例 -> 导入目标盘」的透明安全迁移方案
func BuildWSLMigratePlan(distro, targetDir string) (WSLMigratePlan, error) {
	d, err := ValidateWSLDistroName(distro)
	if err != nil {
		return WSLMigratePlan{}, err
	}
	dir, err := validateWSLWindowsPathArg(targetDir)
	if err != nil {
		return WSLMigratePlan{}, err
	}
	dir = strings.TrimRight(dir, `\/`)
	if dir == "" || strings.HasSuffix(dir, ":") {
		dir += `\` + d
	}
	tarPath := dir + `\` + d + `_migrate_<timestamp>_<pid>.tar`

	qDistro := wslPSQuote(d)
	qDir := wslPSQuote(dir)

	steps := []string{
		fmt.Sprintf(`$distro = '%s'; $targetDir = '%s'`, qDistro, qDir),
		`$LASTEXITCODE = 0; $distros = @(wsl.exe --list --quiet 2>$null | ForEach-Object { ($_ -replace "[\0\uFEFF]","").Trim() } | Where-Object { $_ -ne '' }); ` +
			`if ($distros -notcontains $distro) { ` +
			`$existing = @(if (Test-Path -LiteralPath $targetDir) { Get-ChildItem -LiteralPath $targetDir -File -Filter ($distro + '_migrate*.tar') -ErrorAction SilentlyContinue | Sort-Object LastWriteTime -Descending }); ` +
			`if ($existing.Count -gt 0) { $rec = $existing[0].FullName; ` +
			"throw \"WSL distro '$distro' is not registered; existing backup archive preserved at $rec. Recover manually with: wsl.exe --import `\"$distro`\" `\"$targetDir`\" `\"$rec`\" --version 2\" }; " +
			`throw "WSL distro '$distro' is not registered; aborted before export." }`,
		`$LASTEXITCODE = 0; wsl.exe --shutdown; if ($LASTEXITCODE -ne 0) { Write-Warning "wsl --shutdown exited with code $LASTEXITCODE" }`,
		`New-Item -ItemType Directory -Force -Path $targetDir | Out-Null`,
		`$tar = Join-Path $targetDir ($distro + '_migrate_' + (Get-Date -Format 'yyyyMMdd_HHmmss') + '_' + $PID + '.tar'); if (Test-Path -LiteralPath $tar) { throw "Refusing to overwrite existing export archive at $tar; aborted before export." }`,
		`$LASTEXITCODE = 0; wsl.exe --export "$distro" "$tar"; if ($LASTEXITCODE -ne 0) { if ((Test-Path -LiteralPath $tar) -and (Get-Item -LiteralPath $tar).Length -eq 0) { Remove-Item -LiteralPath $tar -Force -ErrorAction SilentlyContinue }; throw "wsl --export failed with exit code $LASTEXITCODE; aborted before unregister." }`,
		`if (-not (Test-Path -LiteralPath $tar) -or (Get-Item -LiteralPath $tar).Length -le 0) { if ((Test-Path -LiteralPath $tar) -and (Get-Item -LiteralPath $tar).Length -eq 0) { Remove-Item -LiteralPath $tar -Force -ErrorAction SilentlyContinue }; throw "Export archive missing or empty at $tar; aborted before unregister." }`,
		`$LASTEXITCODE = 0; wsl.exe --unregister "$distro"; if ($LASTEXITCODE -ne 0) { ` +
			"throw \"wsl --unregister failed with exit code $LASTEXITCODE; backup archive preserved at $tar. Recover manually with: wsl.exe --import `\"$distro`\" `\"$targetDir`\" `\"$tar`\" --version 2\" }",
		`$LASTEXITCODE = 0; wsl.exe --import "$distro" "$targetDir" "$tar" --version 2; if ($LASTEXITCODE -ne 0) { ` +
			"throw \"wsl --import failed with exit code $LASTEXITCODE; backup archive preserved at $tar for manual recovery: wsl.exe --import `\"$distro`\" `\"$targetDir`\" `\"$tar`\" --version 2\" }",
		`if ($LASTEXITCODE -eq 0) { Remove-Item -LiteralPath $tar -Force -ErrorAction SilentlyContinue }`,
	}
	cmd := "$ErrorActionPreference = 'Stop'; " + strings.Join(steps, "; ")
	return WSLMigratePlan{
		Distro:        d,
		TargetDir:     dir,
		ExportTarPath: tarPath,
		Steps:         steps,
		Command:       cmd,
	}, nil
}

// BuildWSLMigrateCmd 生成可直接在终端透明执行的 WSL2 安全迁移命令串（导出校验通过前绝不执行注销）
func BuildWSLMigrateCmd(distro, targetDir string) string {
	plan, err := BuildWSLMigratePlan(distro, targetDir)
	if err != nil {
		return ""
	}
	return plan.Command
}

func wslPSQuote(s string) string {
	return strings.ReplaceAll(s, "'", "''")
}

func stripUTF8BOM(s string) string {
	return strings.TrimPrefix(s, "\uFEFF")
}

func stripINIInlineComment(v string) string {
	for i := 0; i < len(v); i++ {
		if v[i] == '#' || v[i] == ';' {
			return strings.TrimSpace(v[:i])
		}
	}
	return strings.TrimSpace(v)
}

func extractINIInlineComment(v string) string {
	for i := 0; i < len(v); i++ {
		if v[i] == '#' || v[i] == ';' {
			return strings.TrimSpace(v[i:])
		}
	}
	return ""
}

func decodeWSLOutputBytes(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	// UTF-16LE BOM 或显著包含 \x00 交替字节时按 UTF-16LE 解码
	isUTF16 := len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE
	if !isUTF16 && bytes.IndexByte(raw, 0) >= 0 {
		nulCount := bytes.Count(raw, []byte{0})
		if nulCount*3 >= len(raw) {
			isUTF16 = true
		}
	}
	if !isUTF16 {
		return stripUTF8BOM(string(raw))
	}
	data := raw
	if len(data) >= 2 && data[0] == 0xFF && data[1] == 0xFE {
		data = data[2:]
	}
	n := len(data) / 2
	u16 := make([]uint16, n)
	for i := 0; i < n; i++ {
		u16[i] = binary.LittleEndian.Uint16(data[i*2 : i*2+2])
	}
	return stripUTF8BOM(string(utf16.Decode(u16)))
}
