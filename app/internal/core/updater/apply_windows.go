//go:build windows

package updater

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"agent_deck/internal/kit/i18n"
)

// PrepareApplyScript 准备平滑覆盖升级脚本，并自动透传当前进程的目录/模式启动参数（--data-dir/--config/--portable 等）。
func PrepareApplyScript(kind, downloadedPath, currentExePath, stageDir string) (string, error) {
	return PrepareApplyScriptWithArgs(kind, downloadedPath, currentExePath, stageDir, FilterRestartArgs(os.Args[1:]))
}

// PrepareApplyScriptWithArgs 准备带失败自动回滚、UTF-8 BOM 编码、退出超时保护与完整参数编码的平滑升级 PowerShell 脚本：
//   - installer: 精确等待旧 PID 退出（超时立即中止，绝不绕过未保存保护强行覆盖）-> 静默执行安装包 (/S) 并校验退出码 -> 原样透传参数重启
//   - portable_zip: 解压至临时目录 -> 精确等待旧 PID 退出 -> 原子备份旧 EXE/lib/resources -> 严格替换 ->
//     先启动新版本确认拉起成功，再清理回滚备份与暂存目录；替换或启动任一步失败即从仍存在的回滚备份完整还原旧版本。
func PrepareApplyScriptWithArgs(kind, downloadedPath, currentExePath, stageDir string, launchArgs []string) (string, error) {
	restartWorkingDir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("resolve restart working directory: %w", err)
	}
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		return "", err
	}
	pid := os.Getpid()
	scriptPath := filepath.Join(stageDir, "apply_update.ps1")
	exeDir := filepath.Dir(currentExePath)
	argLine := formatWinCommandLine(FilterRestartArgs(launchArgs))

	var body string
	switch kind {
	case "installer":
		body = fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$oldPid = %d
$installerPath = %s
$targetExe = %s
$exeDir = %s
$restartWorkingDir = %s
$stageDir = %s
$restartArgLine = %s
$errLog = Join-Path $stageDir 'upgrade_error.log'

function Start-TargetProcess {
    $psi = [System.Diagnostics.ProcessStartInfo]::new()
    $psi.FileName = $targetExe
    $psi.WorkingDirectory = $restartWorkingDir
    if (-not [string]::IsNullOrEmpty($restartArgLine)) {
        $psi.Arguments = $restartArgLine
    }
    $psi.UseShellExecute = $false
    $p = [System.Diagnostics.Process]::Start($psi)
    if (-not $p) {
        throw "Failed to launch updated executable: $targetExe"
    }
    return $p
}

try {
    if ($oldPid -gt 0) {
        $oldProc = Get-Process -Id $oldPid -ErrorAction SilentlyContinue
        if ($oldProc) {
            if (-not $oldProc.WaitForExit(30000)) {
                throw "Timed out waiting for previous AgentDeck process (PID=$oldPid) to exit; aborted installer to protect unsaved state"
            }
        }
    }
    $inst = Start-Process -FilePath $installerPath -ArgumentList '/S' -Wait -PassThru
    if (-not $inst -or $inst.ExitCode -ne 0) {
        $code = if ($inst) { $inst.ExitCode } else { -1 }
        throw ("Installer exited with code " + $code)
    }
    if (Test-Path -LiteralPath $targetExe -PathType Leaf) {
        $null = Start-TargetProcess
    }
    Remove-Item -LiteralPath $stageDir -Recurse -Force -ErrorAction SilentlyContinue
} catch {
    [System.IO.File]::WriteAllText($errLog, $_.ToString(), [System.Text.UTF8Encoding]::new($false))
    exit 1
}
`, pid, psSingleQuote(downloadedPath), psSingleQuote(currentExePath), psSingleQuote(exeDir), psSingleQuote(restartWorkingDir), psSingleQuote(stageDir), psSingleQuote(argLine))

	case "portable_zip":
		extractDir := filepath.Join(stageDir, "extracted")
		if err := extractZipSecure(downloadedPath, extractDir); err != nil {
			return "", err
		}
		srcDir, err := findExtractedAppRoot(extractDir)
		if err != nil {
			return "", err
		}
		rollbackDir := filepath.Join(exeDir, fmt.Sprintf(".upgrade_rollback_%d", pid))
		body = fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$oldPid = %d
$srcDir = %s
$exeDir = %s
$restartWorkingDir = %s
$targetExe = %s
$stageDir = %s
$rollbackDir = %s + '_' + [Guid]::NewGuid().ToString('N')
$restartArgLine = %s
$errLog = Join-Path $stageDir 'upgrade_error.log'

function Start-TargetProcess {
    $psi = [System.Diagnostics.ProcessStartInfo]::new()
    $psi.FileName = $targetExe
    $psi.WorkingDirectory = $restartWorkingDir
    if (-not [string]::IsNullOrEmpty($restartArgLine)) {
        $psi.Arguments = $restartArgLine
    }
    $psi.UseShellExecute = $false
    $p = [System.Diagnostics.Process]::Start($psi)
    if (-not $p) {
        throw "Failed to launch updated executable: $targetExe"
    }
    return $p
}

function Restore-Rollback {
    param([string[]]$MovedItems, [string[]]$CopiedItems)
    if (-not (Test-Path -LiteralPath $rollbackDir -PathType Container)) {
        return
    }
    $failures = [System.Collections.Generic.List[string]]::new()
    foreach ($rel in $MovedItems) {
        $dst = Join-Path $exeDir $rel
        $bak = Join-Path $rollbackDir $rel
        if (-not (Test-Path -LiteralPath $bak)) {
            $failures.Add("Missing rollback file: $bak")
            continue
        }
        try {
            if (Test-Path -LiteralPath $dst) {
                Remove-Item -LiteralPath $dst -Recurse -Force -ErrorAction Stop
            }
            Move-Item -LiteralPath $bak -Destination $dst -Force -ErrorAction Stop
        } catch {
            $failures.Add($_.ToString())
        }
    }
    foreach ($rel in $CopiedItems) {
        if ($MovedItems -contains $rel) { continue }
        $dst = Join-Path $exeDir $rel
        try {
            if (Test-Path -LiteralPath $dst) {
                Remove-Item -LiteralPath $dst -Recurse -Force -ErrorAction Stop
            }
        } catch {
            $failures.Add($_.ToString())
        }
    }
    if ($failures.Count -gt 0) {
        throw ("Rollback incomplete; remaining backup preserved at " + $rollbackDir + ": " + ($failures -join '; '))
    }
    if (Test-Path -LiteralPath $rollbackDir) {
        Remove-Item -LiteralPath $rollbackDir -Recurse -Force -ErrorAction Stop
    }
}

$movedItems = [System.Collections.Generic.List[string]]::new()
$copiedItems = [System.Collections.Generic.List[string]]::new()
try {
    if ($oldPid -gt 0) {
        $oldProc = Get-Process -Id $oldPid -ErrorAction SilentlyContinue
        if ($oldProc) {
            if (-not $oldProc.WaitForExit(30000)) {
                throw "Timed out waiting for previous AgentDeck process (PID=$oldPid) to exit"
            }
        }
    }
    Start-Sleep -Milliseconds 300

    # 1. 收集本次需要替换的受管条目（严禁触碰 .\data 与 portable.flag）
    $managed = [System.Collections.Generic.List[string]]::new()
    $managed.Add('agent_deck.exe')
    if (Test-Path -LiteralPath (Join-Path $srcDir 'lib')) { $managed.Add('lib') }
    if (Test-Path -LiteralPath (Join-Path $srcDir 'resources')) { $managed.Add('resources') }
    foreach ($dll in (Get-ChildItem -LiteralPath $srcDir -Filter '*.dll' -File -ErrorAction SilentlyContinue)) {
        $managed.Add($dll.Name)
    }

    New-Item -ItemType Directory -Path $rollbackDir -Force | Out-Null

    # 2. 先将现有受管文件/目录原子移入回滚目录（同分区重命名零拷贝，确保占用检测早暴露且可完整恢复）
    foreach ($rel in $managed) {
        $cur = Join-Path $exeDir $rel
        if (Test-Path -LiteralPath $cur) {
            $bak = Join-Path $rollbackDir $rel
            Move-Item -LiteralPath $cur -Destination $bak -Force
            $movedItems.Add($rel)
        }
    }

    # 3. 逐项复制新版本文件到位，任意失败立即进入 catch 完整回滚旧版本
    foreach ($rel in $managed) {
        $src = Join-Path $srcDir $rel
        $dst = Join-Path $exeDir $rel
        $copiedItems.Add($rel)
        if (Test-Path -LiteralPath $src -PathType Container) {
            Copy-Item -LiteralPath $src -Destination $dst -Recurse -Force
        } elseif (Test-Path -LiteralPath $src -PathType Leaf) {
            Copy-Item -LiteralPath $src -Destination $dst -Force
        }
    }

    if (-not (Test-Path -LiteralPath $targetExe -PathType Leaf)) {
        throw "New agent_deck.exe missing after copy"
    }

    # 4. 先保留回滚备份并启动新版本：若新版本无法拉起，仍可在 catch 中完整回滚到旧版 EXE/DLL
    $null = Start-TargetProcess

    # 5. 仅在确认新版本成功启动后，才清理回滚目录与升级暂存目录
    Remove-Item -LiteralPath $rollbackDir -Recurse -Force -ErrorAction SilentlyContinue
    Remove-Item -LiteralPath $stageDir -Recurse -Force -ErrorAction SilentlyContinue
} catch {
    $failure = $_.ToString()
    try {
        Restore-Rollback -MovedItems $movedItems.ToArray() -CopiedItems $copiedItems.ToArray()
    } catch {
        $failure += "\r\n" + $_.ToString()
    }
    [System.IO.File]::WriteAllText($errLog, $failure, [System.Text.UTF8Encoding]::new($false))
    exit 1
}
`, pid, psSingleQuote(srcDir), psSingleQuote(exeDir), psSingleQuote(restartWorkingDir), psSingleQuote(currentExePath), psSingleQuote(stageDir), psSingleQuote(rollbackDir), psSingleQuote(argLine))

	default:
		return "", i18n.NewError("t_err_updater_unsupported_pkg_kind", "Unsupported update package type: {kind}", i18n.Args{"kind": kind}, nil)
	}

	body = strings.ReplaceAll(body, "\n", "\r\n")
	// Windows PowerShell 5.1 解析 .ps1 脚本时要求 UTF-8 BOM 才能在非 UTF-8 系统代码页（如中文 CP936）下正确解码中文路径字面量
	utf8BOM := []byte{0xEF, 0xBB, 0xBF}
	payload := append(utf8BOM, []byte(body)...)
	if err := os.WriteFile(scriptPath, payload, 0o700); err != nil {
		return "", err
	}
	return scriptPath, nil
}

func psSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// formatWinCommandLine 使用 Windows CreateProcess / CommandLineToArgvW 精确转义规则构造单条命令行参数串，
// 确保带空格、中文、反斜杠或引号的路径参数原样传递给新进程，绝不被 PowerShell 数组拼接拆裂。
func formatWinCommandLine(args []string) string {
	if len(args) == 0 {
		return ""
	}
	escaped := make([]string, 0, len(args))
	for _, a := range args {
		escaped = append(escaped, syscall.EscapeArg(a))
	}
	return strings.Join(escaped, " ")
}

// LaunchApplyScript 以无黑框独立进程方式拉起升级/重置脚本，调用后主程序应立即退出释放文件锁。
// 注意：Windows PowerShell 5.1 在 DETACHED_PROCESS + -WindowStyle Hidden 下会静默退出而不执行脚本，
// 因此严格使用系统绝对路径 powershell.exe + CREATE_NO_WINDOW | CREATE_NEW_PROCESS_GROUP（无黑框且不向子 GUI 传递 SW_HIDE）。
func LaunchApplyScript(scriptPath string) error {
	psExe := "powershell.exe"
	if sysRoot := strings.TrimSpace(os.Getenv("SystemRoot")); sysRoot != "" {
		candidate := filepath.Join(sysRoot, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		if _, err := os.Stat(candidate); err == nil {
			psExe = candidate
		}
	}
	cmd := exec.Command(psExe, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", scriptPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: 0x08000000 | 0x00000200, // CREATE_NO_WINDOW | CREATE_NEW_PROCESS_GROUP
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}

// ValidateResetDataDir 校验待清空的应用数据目录是否满足安全边界，严禁误删盘符根目录、用户主目录或系统目录
func ValidateResetDataDir(dataDir string) error {
	_, err := ValidateResetDataPlan(ResetDataPlan{DataDir: dataDir})
	return err
}

// ValidateResetDataPlan 校验数据根目录与可选独立配置文件路径均满足安全边界
func ValidateResetDataPlan(plan ResetDataPlan) (ResetDataPlan, error) {
	rawDir := strings.TrimSpace(plan.DataDir)
	cleaned := filepath.Clean(rawDir)
	if rawDir == "" || cleaned == "" || cleaned == "." || !filepath.IsAbs(cleaned) {
		return ResetDataPlan{}, i18n.NewError("t_err_updater_reset_unsafe_path", "Refusing to clear unsafe data directory: {path}", i18n.Args{"path": plan.DataDir}, nil)
	}
	if filepath.Dir(cleaned) == cleaned {
		return ResetDataPlan{}, i18n.NewError("t_err_updater_reset_unsafe_path", "Refusing to clear unsafe data directory: {path}", i18n.Args{"path": cleaned}, nil)
	}
	if home, err := os.UserHomeDir(); err == nil && strings.EqualFold(filepath.Clean(home), cleaned) {
		return ResetDataPlan{}, i18n.NewError("t_err_updater_reset_unsafe_path", "Refusing to clear unsafe data directory: {path}", i18n.Args{"path": cleaned}, nil)
	}
	for _, envKey := range []string{"APPDATA", "LOCALAPPDATA", "ProgramFiles", "ProgramFiles(x86)", "SystemRoot", "TEMP", "TMP"} {
		if v := strings.TrimSpace(os.Getenv(envKey)); v != "" && strings.EqualFold(filepath.Clean(v), cleaned) {
			return ResetDataPlan{}, i18n.NewError("t_err_updater_reset_unsafe_path", "Refusing to clear unsafe data directory: {path}", i18n.Args{"path": cleaned}, nil)
		}
	}

	cleanedCfg := ""
	if rawCfg := strings.TrimSpace(plan.ConfigFile); rawCfg != "" {
		c := filepath.Clean(rawCfg)
		if !filepath.IsAbs(c) || filepath.Dir(c) == c {
			return ResetDataPlan{}, i18n.NewError("t_err_updater_reset_unsafe_path", "Refusing to clear unsafe data directory: {path}", i18n.Args{"path": rawCfg}, nil)
		}
		if info, err := os.Stat(c); err == nil && info.IsDir() {
			return ResetDataPlan{}, i18n.NewError("t_err_updater_reset_unsafe_path", "Refusing to clear unsafe data directory: {path}", i18n.Args{"path": c}, nil)
		}
		cleanedCfg = c
	}

	out := ResetDataPlan{DataDir: cleaned, ConfigFile: cleanedCfg}
	base := strings.ToLower(filepath.Base(cleaned))
	if base == "data" || base == "agent_deck" || base == "agent_deck_dev" || base == "dev_data" {
		return out, nil
	}
	for _, marker := range []string{
		"meta.json",
		filepath.Join("config", "config.toml"),
		filepath.Join("core", "agent_deck.db"),
		filepath.Join("kv", "pebble"),
		filepath.Join("analytics", "metrics.duckdb"),
		filepath.Join("logs", "changelog.jsonl"),
		filepath.Join("profiles", "config_profiles.vault"),
	} {
		if _, err := os.Stat(filepath.Join(cleaned, marker)); err == nil {
			return out, nil
		}
	}
	if cleanedCfg != "" {
		if info, err := os.Stat(cleanedCfg); err == nil && !info.IsDir() {
			return out, nil
		}
	}
	return ResetDataPlan{}, i18n.NewError("t_err_updater_reset_unsafe_path", "Refusing to clear unsafe data directory: {path}", i18n.Args{"path": cleaned}, nil)
}

// PrepareResetDataScript 生成脱离进程执行的「等待退出 -> 按白名单清理 AgentDeck 自身数据 -> 原参数重启」PowerShell 脚本
func PrepareResetDataScript(dataDir, currentExePath string) (string, error) {
	return PrepareResetDataScriptWithPlan(ResetDataPlan{DataDir: dataDir}, currentExePath, FilterRestartArgs(os.Args[1:]))
}

// PrepareResetDataScriptWithConfig 生成同时清理数据根目录与显式独立配置文件（--config）的重置脚本
func PrepareResetDataScriptWithConfig(dataDir, configFile, currentExePath string) (string, error) {
	return PrepareResetDataScriptWithPlan(ResetDataPlan{DataDir: dataDir, ConfigFile: configFile}, currentExePath, FilterRestartArgs(os.Args[1:]))
}

// PrepareResetDataScriptWithArgs 生成带安全校验、退出等待、文件锁重试与参数透传的清空并重启脚本（位于系统临时目录，绝不置于 dataDir 内部）
func PrepareResetDataScriptWithArgs(dataDir, currentExePath string, launchArgs []string) (string, error) {
	return PrepareResetDataScriptWithPlan(ResetDataPlan{DataDir: dataDir}, currentExePath, launchArgs)
}

// PrepareResetDataScriptWithPlan 按严格白名单仅清理 AgentDeck 自身管理的数据文件与子目录（绝不误删共享目录中的用户源码或其他文件）
func PrepareResetDataScriptWithPlan(plan ResetDataPlan, currentExePath string, launchArgs []string) (string, error) {
	return prepareResetDataScriptWithPID(plan, currentExePath, launchArgs, os.Getpid())
}

func prepareResetDataScriptWithPID(plan ResetDataPlan, currentExePath string, launchArgs []string, oldPID int) (string, error) {
	valid, err := ValidateResetDataPlan(plan)
	if err != nil {
		return "", err
	}
	if plan.Targets == nil {
		plan, err = PlanResetData(valid.DataDir, valid.ConfigFile)
		if err != nil {
			return "", err
		}
	}
	plan.DataDir, plan.ConfigFile = valid.DataDir, valid.ConfigFile
	for _, target := range plan.Targets {
		base := plan.DataDir
		if !resetPathWithin(base, target.Path) {
			if plan.ConfigFile == "" || filepath.Dir(target.Path) != filepath.Dir(plan.ConfigFile) || target.Directory {
				return "", fmt.Errorf("reset target outside owned locations: %s", target.Path)
			}
			base = filepath.Dir(plan.ConfigFile)
		}
		if filepath.Clean(target.Path) == filepath.Clean(base) || !resetPathWithoutLinks(base, target.Path) {
			return "", fmt.Errorf("unsafe reset target: %s", target.Path)
		}
	}
	workingDir, err := os.Getwd()
	if err != nil {
		workingDir = filepath.Dir(currentExePath)
	}
	stageDir, err := os.MkdirTemp("", "agent_deck_reset_*")
	if err != nil {
		return "", err
	}
	scriptPath := filepath.Join(stageDir, "reset_and_relaunch.ps1")
	planPath := filepath.Join(stageDir, "reset_plan.json")
	raw, err := json.MarshalIndent(plan, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(planPath, raw, 0o600); err != nil {
		return "", err
	}
	body := fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$oldPid = %d
$planPath = %s
$targetExe = %s
$workingDir = %s
$stageDir = %s
$restartArgLine = %s
$plan = [System.IO.File]::ReadAllText($planPath) | ConvertFrom-Json
$resultPath = Join-Path $stageDir 'reset_result.json'
$preserved = [System.Collections.Generic.List[string]]::new()
foreach ($path in $plan.preserved) { $preserved.Add([string]$path) }

function Test-UnlinkedPath([string]$Path) {
    $current = $Path
    while (-not [string]::IsNullOrEmpty($current)) {
        if (Test-Path -LiteralPath $current) {
            $item = Get-Item -LiteralPath $current -Force -ErrorAction Stop
            if (($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) { return $false }
        }
        $parent = [System.IO.Path]::GetDirectoryName($current)
        if ($parent -eq $current) { break }
        $current = $parent
    }
    return $true
}

function Test-ExpectedContent([string]$Path, [string]$Expected) {
    if ([string]::IsNullOrEmpty($Expected)) { return $true }
    $stream = $null
    $hasher = [System.Security.Cryptography.SHA256]::Create()
    try {
        $stream = [System.IO.File]::OpenRead($Path)
        $actual = [BitConverter]::ToString($hasher.ComputeHash($stream)).Replace('-', '').ToLowerInvariant()
        return $actual -eq $Expected
    } catch { return $false }
    finally { if ($stream) { $stream.Dispose() }; $hasher.Dispose() }
}

function Test-UnlinkedTree([string]$Path) {
    if (-not (Test-UnlinkedPath $Path)) { return $false }
    $dirs = [System.Collections.Generic.Queue[string]]::new()
    $dirs.Enqueue($Path)
    while ($dirs.Count -gt 0) {
        foreach ($item in (Get-ChildItem -LiteralPath $dirs.Dequeue() -Force -ErrorAction Stop)) {
            if (($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) { return $false }
            if ($item.PSIsContainer) { $dirs.Enqueue($item.FullName) }
        }
    }
    return $true
}

try {
    if ($oldPid -gt 0) {
        $oldProc = Get-Process -Id $oldPid -ErrorAction SilentlyContinue
        if ($oldProc -and -not $oldProc.WaitForExit(30000)) { throw 'Timed out waiting for AgentDeck to close' }
    }
    $parents = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::OrdinalIgnoreCase)
    foreach ($target in $plan.targets) {
        $path = [string]$target.path
        if (-not (Test-Path -LiteralPath $path)) { continue }
        $item = Get-Item -LiteralPath $path -Force -ErrorAction Stop
        if (-not (Test-UnlinkedPath $path) -or $item.PSIsContainer -ne [bool]$target.directory) {
            $preserved.Add($path)
            continue
        }
        if ($target.directory -and -not (Test-UnlinkedTree $path)) { $preserved.Add($path); continue }
        for ($attempt = 0; $attempt -lt 12; $attempt++) {
            try {
                if (-not (Test-UnlinkedPath $path)) { $preserved.Add($path); break }
                if (-not (Test-ExpectedContent $path ([string]$target.expectedSHA256))) { $preserved.Add($path); break }
                if ($target.directory) { Remove-Item -LiteralPath $path -Recurse -Force -ErrorAction Stop }
                else { Remove-Item -LiteralPath $path -Force -ErrorAction Stop }
                break
            } catch {
                if ($attempt -eq 11) { throw }
                Start-Sleep -Milliseconds 300
            }
        }
        $parent = [System.IO.Path]::GetDirectoryName($path)
        while ($parent -and $parent.StartsWith(([string]$plan.dataDir).TrimEnd([System.IO.Path]::DirectorySeparatorChar) + [System.IO.Path]::DirectorySeparatorChar, [StringComparison]::OrdinalIgnoreCase)) {
            $null = $parents.Add($parent)
            $parent = [System.IO.Path]::GetDirectoryName($parent)
        }
    }
    foreach ($dir in ($parents | Sort-Object Length -Descending)) {
        if ((Test-UnlinkedPath $dir) -and (Test-Path -LiteralPath $dir -PathType Container)) {
            if (@(Get-ChildItem -LiteralPath $dir -Force).Count -eq 0) { Remove-Item -LiteralPath $dir -Force }
        }
    }
    $report = @{ preserved = @($preserved); completed = $true } | ConvertTo-Json -Depth 5
    [System.IO.File]::WriteAllText($resultPath, $report, [System.Text.UTF8Encoding]::new($false))
    if (Test-Path -LiteralPath $targetExe -PathType Leaf) {
        $psi = [System.Diagnostics.ProcessStartInfo]::new()
        $psi.FileName = $targetExe
        $psi.WorkingDirectory = $workingDir
        $psi.Arguments = $restartArgLine
        $psi.UseShellExecute = $false
        $null = [System.Diagnostics.Process]::Start($psi)
    }
    if ($preserved.Count -eq 0) { Remove-Item -LiteralPath $stageDir -Recurse -Force }
} catch {
    [System.IO.File]::WriteAllText((Join-Path $stageDir 'reset_error.log'), $_.ToString(), [System.Text.UTF8Encoding]::new($false))
    exit 1
}
`, oldPID, psSingleQuote(planPath), psSingleQuote(currentExePath), psSingleQuote(workingDir), psSingleQuote(stageDir), psSingleQuote(formatWinCommandLine(FilterRestartArgs(launchArgs))))
	payload := append([]byte{0xEF, 0xBB, 0xBF}, []byte(strings.ReplaceAll(body, "\n", "\r\n"))...)
	if err := os.WriteFile(scriptPath, payload, 0o700); err != nil {
		return "", err
	}
	return scriptPath, nil
}
