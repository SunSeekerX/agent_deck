package termkit

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"strings"
)

const (
	shellInitPowerShellFilename = "agentdeck_shell_init.ps1"
	shellInitBashFilename       = "agentdeck_shell_init.bash"
)

// ShellIntegrationPlan 描述会话级零污染 OSC 133 / CWD Shell Integration 的最终启动方案。
type ShellIntegrationPlan struct {
	Program   string
	Args      []string
	ExtraEnv  map[string]string
	TempFiles []string
	Injected  bool
}

// PrepareShellIntegration 为交互式 PowerShell / WSL / Bash 会话生成零污染会话级 OSC 133 Shell Integration 方案：
//   - 严禁修改用户本机 ~/.bashrc / ~/.zshrc / $PROFILE；
//   - enabled == false 或检测到非交互式参数（如 -Command / -c / -File / -EncodedCommand / -- / -e）时原样返回不干扰；
//   - PowerShell 在 tempDir 原子写入并按内容哈希幂等复用 agentdeck_shell_init.ps1，追加 -NoExit -File <path>（保留 -NoLogo）；
//   - WSL 默认交互式会话仅当参数仅含 -d / -u / --cd / --shell-type 时注入安全会话引导，失败自动优雅退回用户原登录 Shell。
func PrepareShellIntegration(shellFamily string, isWSL bool, program string, args []string, tempDir string, enabled bool) ShellIntegrationPlan {
	plan := ShellIntegrationPlan{
		Program: program,
		Args:    append([]string(nil), args...),
	}
	if !enabled || strings.TrimSpace(program) == "" {
		return plan
	}

	if isWSL {
		if !isInteractiveWSLArgs(args) {
			return plan
		}
		// 必须使用 -e（--exec）直接 execvp /bin/sh，避免 wsl.exe -- 将脚本文本再次交给外层登录 Shell
		// 解析导致 $ad_sh 等变量提前展开为空串（引发 /bin/sh: exec: : Permission denied / 退出码 126）。
		plan.Args = append(plan.Args, "-e", "/bin/sh", "-c", wslShellIntegrationBootstrap())
		plan.ExtraEnv = map[string]string{
			"AGENT_DECK_SHELL_INTEGRATION": "1",
		}
		plan.Injected = true
		return plan
	}

	family := strings.ToLower(strings.TrimSpace(shellFamily))
	if family == "" {
		family = detectShellFamily(program)
	}

	switch family {
	case "pwsh", "powershell":
		if !isInteractivePowerShellArgs(args) {
			return plan
		}
		scriptPath, err := ensureIdempotentInitScript(tempDir, shellInitPowerShellFilename, powershellShellInitScript)
		if err != nil {
			return plan
		}
		outArgs := append([]string(nil), args...)
		if !hasPowerShellFlag(outArgs, "-noexit", "-noe") {
			outArgs = append(outArgs, "-NoExit")
		}
		outArgs = append(outArgs, "-File", scriptPath)
		plan.Args = outArgs
		plan.ExtraEnv = map[string]string{
			"AGENT_DECK_SHELL_INTEGRATION": "1",
		}
		plan.TempFiles = []string{scriptPath}
		plan.Injected = true
		return plan

	case "bash":
		if !isInteractiveBashArgs(args) {
			return plan
		}
		scriptPath, err := ensureIdempotentInitScript(tempDir, shellInitBashFilename, bashShellInitScript)
		if err != nil {
			return plan
		}
		// bash --login 会忽略 --rcfile，因此改为 --rcfile <script> -i，并在脚本内优先加载登录配置与 ~/.bashrc。
		plan.Args = []string{"--rcfile", filepath.ToSlash(scriptPath), "-i"}
		plan.ExtraEnv = map[string]string{
			"AGENT_DECK_SHELL_INTEGRATION": "1",
		}
		plan.TempFiles = []string{scriptPath}
		plan.Injected = true
		return plan
	}

	return plan
}

// isInteractivePowerShellArgs 严格判断 PowerShell 参数是否属于纯交互式会话启动（无脚本/命令执行参数）。
func isInteractivePowerShellArgs(args []string) bool {
	expectValue := false
	for _, raw := range args {
		tok := strings.TrimSpace(raw)
		if tok == "" {
			continue
		}
		if expectValue {
			expectValue = false
			continue
		}
		if tok[0] != '-' && tok[0] != '/' {
			// 裸位置参数会被 PowerShell 当作命令或脚本执行
			return false
		}
		norm := "-" + strings.ToLower(tok[1:])
		if idx := strings.IndexAny(norm, ":="); idx > 0 {
			flagName := norm[:idx]
			switch flagName {
			case "-workingdirectory", "-wd",
				"-executionpolicy", "-ep",
				"-windowstyle", "-w",
				"-settingsfile",
				"-configurationname":
				continue
			default:
				return false
			}
		}
		switch norm {
		case "-nologo", "-nol",
			"-noexit", "-noe",
			"-noprofile", "-nop",
			"-noprofileloadtime",
			"-login", "-l",
			"-interactive", "-i",
			"-mta", "-sta":
			continue
		case "-workingdirectory", "-wd",
			"-executionpolicy", "-ep",
			"-windowstyle", "-w",
			"-settingsfile",
			"-configurationname":
			expectValue = true
			continue
		default:
			// 包含 -Command / -c / -File / -f / -EncodedCommand / -NonInteractive / -Version 等全部视为非交互
			return false
		}
	}
	return !expectValue
}

func hasPowerShellFlag(args []string, names ...string) bool {
	for _, raw := range args {
		tok := strings.TrimSpace(raw)
		if len(tok) < 2 || (tok[0] != '-' && tok[0] != '/') {
			continue
		}
		norm := "-" + strings.ToLower(tok[1:])
		for _, n := range names {
			if norm == n {
				return true
			}
		}
	}
	return false
}

// isInteractiveWSLArgs 严格判断 wsl.exe 参数是否仅启动默认交互式 Shell（仅允许 -d / -u / --cd / --shell-type，不含 -- 或 -e 业务命令）。
func isInteractiveWSLArgs(args []string) bool {
	expectValue := false
	expectShellType := false
	for _, raw := range args {
		tok := strings.TrimSpace(raw)
		if tok == "" {
			continue
		}
		if expectShellType {
			lowerVal := strings.ToLower(tok)
			if lowerVal != "standard" && lowerVal != "login" {
				return false
			}
			expectShellType = false
			continue
		}
		if expectValue {
			expectValue = false
			continue
		}
		lower := strings.ToLower(tok)
		switch lower {
		case "-d", "--distribution", "-u", "--user", "--cd":
			expectValue = true
		case "--shell-type":
			expectShellType = true
		default:
			if strings.HasPrefix(lower, "--distribution=") ||
				strings.HasPrefix(lower, "--user=") ||
				strings.HasPrefix(lower, "--cd=") {
				continue
			}
			if strings.HasPrefix(lower, "--shell-type=") {
				v := strings.TrimPrefix(lower, "--shell-type=")
				if v != "standard" && v != "login" {
					return false
				}
				continue
			}
			// 出现 -- / -e / --exec / 管理子命令或任何位置命令参数时绝不注入
			return false
		}
	}
	return !expectValue && !expectShellType
}

// isInteractiveBashArgs 严格判断本地 bash（如 Git Bash）参数是否仅用于交互式登录会话（如 --login -i）。
func isInteractiveBashArgs(args []string) bool {
	for _, raw := range args {
		tok := strings.TrimSpace(raw)
		if tok == "" {
			continue
		}
		switch tok {
		case "-i", "--interactive", "-l", "--login", "-li", "-il":
			continue
		default:
			// 包含 -c / -lc / -lic / --rcfile / --norc / --noprofile / 脚本路径等均不干扰
			return false
		}
	}
	return true
}

// ensureIdempotentInitScript 按内容 SHA-256 哈希幂等复用初始化脚本：
// 内容一致时零磁盘写入、零临时文件堆积；不一致时通过同目录临时文件原子替换。
func ensureIdempotentInitScript(tempDir, filename, content string) (string, error) {
	dir := strings.TrimSpace(tempDir)
	if dir == "" {
		dir = os.TempDir()
	}
	target := filepath.Join(dir, filename)
	wantBytes := []byte(content)
	wantSum := sha256.Sum256(wantBytes)

	if existing, err := os.ReadFile(target); err == nil {
		if sha256.Sum256(existing) == wantSum {
			return target, nil
		}
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, filename+".*.tmp")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(wantBytes); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := os.Rename(tmpPath, target); err != nil {
		_ = os.Remove(tmpPath)
		// 并发初始化时另一会话可能已写入完全一致的内容，二次校验一致即视为成功复用。
		if existing, rerr := os.ReadFile(target); rerr == nil && sha256.Sum256(existing) == wantSum {
			return target, nil
		}
		// Windows 杀软/索引器短时以共享读打开 target 时 MoveFileExW 可能报共享冲突，回退原地覆盖修复。
		if werr := os.WriteFile(target, wantBytes, 0o644); werr == nil {
			return target, nil
		}
		return "", err
	}
	return target, nil
}

// powershellShellInitScript 保持纯 ASCII 编码，确保在 Windows PowerShell 5.1 与 PowerShell 7+ 下均无 BOM/编码兼容隐患。
const powershellShellInitScript = `# AgentDeck session-scoped OSC 133 + OSC 633;E + OSC 9;9 Shell Integration (non-invasive)
if (-not $global:__AgentDeckShellIntegrationLoaded) {
    $global:__AgentDeckShellIntegrationLoaded = $true
    $global:__AgentDeckHasExecuted = $false
    $global:__AgentDeckHistSeeded = $true
    $global:__AgentDeckHistSeedCmds = $null
    $global:__AgentDeckHistOrigKeys = $null
    $global:__AgentDeckRemembered = $null
    $global:__AgentDeckSeeding = $false

    function global:__AgentDeckEscapeOsc633([string]$s) {
        if ([string]::IsNullOrEmpty($s)) { return "" }
        $sb = [System.Text.StringBuilder]::new($s.Length)
        for ($i = 0; $i -lt $s.Length; $i++) {
            $ch = $s[$i]
            $code = [int]$ch
            if ($ch -eq '\') {
                [void]$sb.Append('\\')
            } elseif ($ch -eq ';') {
                [void]$sb.Append('\x3b')
            } elseif ($code -lt 32 -or $code -eq 127) {
                [void]$sb.AppendFormat('\x{0:x2}', $code)
            } else {
                [void]$sb.Append($ch)
            }
        }
        return $sb.ToString()
    }

    # Keep PSReadLine responsible for native locking, shared history and save policy.
    $global:__AgentDeckHistoryFilter = [Func[string,object]]{
        param([string]$line)
        if ($global:__AgentDeckSeeding) { return [Microsoft.PowerShell.AddToHistoryOption]::MemoryOnly }
        if ([string]::IsNullOrWhiteSpace($line) -or [char]::IsWhiteSpace($line[0])) {
            return [Microsoft.PowerShell.AddToHistoryOption]::SkipAdding
        }
        $decision = [Microsoft.PowerShell.AddToHistoryOption]::MemoryAndFile
        if ($null -ne $global:__AgentDeckPriorHandler) {
            try { $decision = $global:__AgentDeckPriorHandler.Invoke($line) }
            catch { return [Microsoft.PowerShell.AddToHistoryOption]::SkipAdding }
        }
        if ($null -ne $decision -and $decision.ToString() -in @('True','MemoryAndFile','2')) {
            $global:__AgentDeckRemembered = $line
        }
        return $decision
    }
    $global:__AgentDeckExitHook = $false
    function global:__AgentDeckWrapHistory {
        try {
            $options = Get-PSReadLineOption -ErrorAction Stop
            $current = $options.AddToHistoryHandler
            if (-not $global:__AgentDeckExitHook -and $options.HistorySaveStyle.ToString() -eq 'SaveAtExit') {
                # An explicit exit under ConPTY may not trigger the console-close event.
                $null = Register-EngineEvent -SourceIdentifier PowerShell.Exiting -SupportEvent -Action {
                    if ((Get-PSReadLineOption).HistorySaveStyle.ToString() -eq 'SaveAtExit') {
                        Set-PSReadLineOption -HistorySaveStyle SaveIncrementally -AddToHistoryHandler { [Microsoft.PowerShell.AddToHistoryOption]::MemoryOnly } -ErrorAction Stop
                        [Microsoft.PowerShell.PSConsoleReadLine]::AddToHistory('# AgentDeck')
                    }
                } -ErrorAction Stop
                $global:__AgentDeckExitHook = $true
            }
            if ($current -ne $global:__AgentDeckHistoryFilter) {
                $global:__AgentDeckPriorHandler = $current
                Set-PSReadLineOption -AddToHistoryHandler $global:__AgentDeckHistoryFilter -ErrorAction Stop
            }
        } catch {}
    }

    $global:__AgentDeckApplyHistSeed = {
        if ($global:__AgentDeckHistSeeded) { return }
        $global:__AgentDeckHistSeeded = $true
        try {
            if ($null -ne $global:__AgentDeckHistOrigKeys) {
                foreach ($__k in @($global:__AgentDeckHistOrigKeys.Keys)) {
                    $__fn = $global:__AgentDeckHistOrigKeys[$__k]
                    try { Set-PSReadLineKeyHandler -Chord $__k -Function $__fn -ErrorAction SilentlyContinue } catch {}
                }
                $global:__AgentDeckHistOrigKeys = $null
            }
            $__cmds = $global:__AgentDeckHistSeedCmds
            $global:__AgentDeckHistSeedCmds = $null
            if ($null -eq $__cmds -or $__cmds.Count -eq 0) { return }
            if ((Get-PSReadLineOption).AddToHistoryHandler -ne $global:__AgentDeckHistoryFilter) { return }
            $global:__AgentDeckSeeding = $true
            foreach ($__c in $__cmds) {
                [Microsoft.PowerShell.PSConsoleReadLine]::AddToHistory($__c)
            }
        } catch {} finally { $global:__AgentDeckSeeding = $false }
    }

    $__ad_seedPath = $env:AGENT_DECK_HIST_SEED
    if (-not [string]::IsNullOrWhiteSpace($__ad_seedPath)) {
        Remove-Item Env:\AGENT_DECK_HIST_SEED -ErrorAction SilentlyContinue
        if ($__ad_seedPath -match '[\\/]hist_seeds[\\/]hist_seed_[a-zA-Z0-9_-]+_[a-f0-9]{32}\.txt$' -and (Test-Path -LiteralPath $__ad_seedPath -PathType Leaf)) {
            try {
                $__ad_rawLines = [System.IO.File]::ReadAllLines($__ad_seedPath, [System.Text.Encoding]::UTF8)
                $__ad_list = [System.Collections.Generic.List[string]]::new()
                foreach ($__ad_b64 in $__ad_rawLines) {
                    if ([string]::IsNullOrWhiteSpace($__ad_b64)) { continue }
                    try {
                        $__ad_cmd = [System.Text.Encoding]::UTF8.GetString([System.Convert]::FromBase64String($__ad_b64.Trim()))
                        if (-not [string]::IsNullOrWhiteSpace($__ad_cmd)) {
                            [void]$__ad_list.Add($__ad_cmd)
                        }
                    } catch {}
                }
                if ($__ad_list.Count -gt 0) {
                    $global:__AgentDeckHistSeedCmds = $__ad_list
                    $global:__AgentDeckHistSeeded = $false
                    if (Get-Command Get-PSReadLineKeyHandler -ErrorAction SilentlyContinue) {
                        $__boundMap = @{}
                        foreach ($__h in (Get-PSReadLineKeyHandler -Bound -ErrorAction SilentlyContinue)) {
                            if (-not [string]::IsNullOrEmpty($__h.Key)) {
                                $__boundMap[$__h.Key.ToLowerInvariant()] = $__h.Function
                            }
                        }
                        $__origMap = @{}
                        foreach ($__chord in @('UpArrow', 'Ctrl+r', 'F8', 'Shift+F8')) {
                            $__curFn = $__boundMap[$__chord.ToLowerInvariant()]
                            if ($__curFn -in @('PreviousHistory', 'HistorySearchBackward', 'ReverseSearchHistory', 'HistorySearchForward', 'ForwardSearchHistory')) {
                                $__origMap[$__chord] = $__curFn
                                $__wrapper = & {
                                    param($__targetFn)
                                    {
                                        param($key, $arg)
                                        & $global:__AgentDeckApplyHistSeed
                                        switch ($__targetFn) {
                                            'PreviousHistory' { [Microsoft.PowerShell.PSConsoleReadLine]::PreviousHistory($key, $arg) }
                                            'HistorySearchBackward' { [Microsoft.PowerShell.PSConsoleReadLine]::HistorySearchBackward($key, $arg) }
                                            'ReverseSearchHistory' { [Microsoft.PowerShell.PSConsoleReadLine]::ReverseSearchHistory($key, $arg) }
                                            'HistorySearchForward' { [Microsoft.PowerShell.PSConsoleReadLine]::HistorySearchForward($key, $arg) }
                                            'ForwardSearchHistory' { [Microsoft.PowerShell.PSConsoleReadLine]::ForwardSearchHistory($key, $arg) }
                                        }
                                    }.GetNewClosure()
                                } $__curFn
                                try { Set-PSReadLineKeyHandler -Chord $__chord -ScriptBlock $__wrapper -ErrorAction SilentlyContinue } catch {}
                            }
                        }
                        if ($__origMap.Count -gt 0) {
                            $global:__AgentDeckHistOrigKeys = $__origMap
                        }
                    }
                }
            } catch {}
            Remove-Item -LiteralPath $__ad_seedPath -Force -ErrorAction SilentlyContinue
        }
    }

    if (Test-Path Function:\prompt) {
        $global:__AgentDeckOrigPrompt = (Get-Item Function:\prompt).ScriptBlock
    } else {
        $global:__AgentDeckOrigPrompt = {
            "PS $($executionContext.SessionState.Path.CurrentLocation)$('>' * ($nestedPromptLevel + 1)) "
        }
    }

    function global:prompt {
        $__ad_ok = $?
        $__ad_last = $global:LASTEXITCODE
        $__ad_esc = [char]27
        $__ad_bel = [char]7
        $__ad_q = [char]34

        if ($global:__AgentDeckHasExecuted) {
            $__ad_code = 0
            if (-not $__ad_ok) {
                if ($null -ne $__ad_last -and $__ad_last -ne 0) {
                    $__ad_code = [int]$__ad_last
                } else {
                    $__ad_code = 1
                }
            }
            [Console]::Write("${__ad_esc}]133;D;${__ad_code}${__ad_bel}")
        } else {
            $global:__AgentDeckHasExecuted = $true
            [Console]::Write("${__ad_esc}]633;P;HasExplicitCmd=1${__ad_bel}")
            [Console]::Write("${__ad_esc}]133;D${__ad_bel}")
        }

        try {
            $__ad_loc = $executionContext.SessionState.Path.CurrentLocation
            if ($null -ne $__ad_loc -and $__ad_loc.Provider.Name -eq 'FileSystem') {
                $__ad_pwd = $__ad_loc.ProviderPath
                [Console]::Write("${__ad_esc}]9;9;${__ad_q}${__ad_pwd}${__ad_q}${__ad_bel}")
            }
        } catch {}

        [Console]::Write("${__ad_esc}]133;A${__ad_bel}")

        $__ad_promptText = ""
        try {
            $__ad_promptText = (& $global:__AgentDeckOrigPrompt)
        } catch {
            $__ad_promptText = "PS> "
        }

        $global:LASTEXITCODE = $__ad_last
        return "${__ad_promptText}${__ad_esc}]133;B${__ad_bel}"
    }

    if (Test-Path Function:\PSConsoleHostReadLine) {
        $global:__AgentDeckOrigReadLine = (Get-Item Function:\PSConsoleHostReadLine).ScriptBlock
        function global:PSConsoleHostReadLine {
            __AgentDeckWrapHistory
            $global:__AgentDeckRemembered = $null
            $__ad_line = & $global:__AgentDeckOrigReadLine
            $__ad_allowed = $false
            try {
                $__ad_allowed = $global:__AgentDeckRemembered -ceq $__ad_line -and (Get-PSReadLineOption).HistorySaveStyle.ToString() -ne 'SaveNothing'
            } catch {}
            $global:__AgentDeckRemembered = $null
            if (-not $global:__AgentDeckHistSeeded) {
                & $global:__AgentDeckApplyHistSeed
                if ($__ad_allowed) {
                    try {
                        $global:__AgentDeckSeeding = $true
                        [Microsoft.PowerShell.PSConsoleReadLine]::AddToHistory($__ad_line)
                    } catch {} finally { $global:__AgentDeckSeeding = $false }
                }
            }
            $__ad_emitted = $false
            if ($__ad_allowed -and -not [string]::IsNullOrWhiteSpace($__ad_line)) {
                try {
                    if ([System.Text.Encoding]::UTF8.GetByteCount($__ad_line) -le 4096) {
                        $__ad_escaped = __AgentDeckEscapeOsc633 $__ad_line
                        if ([System.Text.Encoding]::UTF8.GetByteCount($__ad_escaped) -le 12288) {
                            [Console]::Write("$([char]27)]633;E;${__ad_escaped}$([char]7)")
                            $__ad_emitted = $true
                        }
                    }
                } catch {}
            }
            if (-not $__ad_emitted) {
                [Console]::Write("$([char]27)]633;E;$([char]7)")
            }
            [Console]::Write("$([char]27)]133;C$([char]7)")
            return $__ad_line
        }
    }
}
`

const bashShellInitScript = `# AgentDeck session-scoped OSC 133 + OSC 633;E + OSC 7 Shell Integration (non-invasive)
if [ -r /etc/profile ]; then
  . /etc/profile
fi
if [ -r "$HOME/.bash_profile" ]; then
  . "$HOME/.bash_profile"
elif [ -r "$HOME/.bash_login" ]; then
  . "$HOME/.bash_login"
elif [ -r "$HOME/.profile" ]; then
  . "$HOME/.profile"
elif [ -r "$HOME/.bashrc" ]; then
  . "$HOME/.bashrc"
fi

if [ -z "${__AGENTDECK_SI_LOADED:-}" ]; then
  __AGENTDECK_SI_LOADED=1
  __AGENTDECK_SI_HAS_EXEC=0
  __AGENTDECK_LAST_HLINE=""

  __agentdeck_emit_633e() {
    local __ad_s="$1"
    local __ad_blen
    if [ -z "${__ad_s}" ]; then
      printf '\033]633;E;\007'
      return 0
    fi
    case "${__ad_s}" in
      ' '*|$'\t'*)
        printf '\033]633;E;\007'
        return 0
        ;;
    esac
    local LC_ALL=C
    __ad_blen="${#__ad_s}"
    if [ "${__ad_blen}" -gt 4096 ]; then
      printf '\033]633;E;\007'
      return 0
    fi
    __ad_s="${__ad_s//\\/\\\\}"
    __ad_s="${__ad_s//;/\\x3b}"
    __ad_s="${__ad_s//$'\n'/\\x0a}"
    __ad_s="${__ad_s//$'\r'/\\x0d}"
    if [ "${#__ad_s}" -gt 12288 ]; then
      printf '\033]633;E;\007'
      return 0
    fi
    printf '\033]633;E;%s\007' "${__ad_s}"
  }

  __agentdeck_seed_history_once() {
    if [ -n "${AGENT_DECK_HIST_SEED:-}" ]; then
      local __ad_seed="${AGENT_DECK_HIST_SEED}"
      unset AGENT_DECK_HIST_SEED
      if [[ "${__ad_seed}" == */hist_seeds/hist_seed_*_????????????????????????????????.txt && -f "${__ad_seed}" && ! -L "${__ad_seed}" && -r "${__ad_seed}" ]]; then
        builtin history -r "${__ad_seed}" 2>/dev/null || true
        command rm -f -- "${__ad_seed}" 2>/dev/null || true
      fi
    fi
  }

  __agentdeck_preexec() {
    local __ad_hline __ad_hcmd
    __ad_hline="$(HISTTIMEFORMAT='' builtin history 1 2>/dev/null || true)"
    if [[ -n "$__ad_hline" && "$__ad_hline" != "$__AGENTDECK_LAST_HLINE" ]]; then
      __ad_hcmd="${__ad_hline#"${__ad_hline%%[![:space:]]*}"}"
      __ad_hcmd="${__ad_hcmd#"${__ad_hcmd%%[[:space:]]*}"}"
      case "$__ad_hcmd" in
        '  '*) __ad_hcmd="${__ad_hcmd#  }" ;;
        '* '*) __ad_hcmd="${__ad_hcmd#\* }" ;;
        *) __ad_hcmd="" ;;
      esac
      __agentdeck_emit_633e "$__ad_hcmd"
    else
      printf '\033]633;E;\007'
    fi
    printf '\033]133;C\007'
  }

  __agentdeck_precmd() {
    local __ad_rc=$?
    if [ "${__AGENTDECK_SI_HAS_EXEC}" = "1" ]; then
      printf '\033]133;D;%s\007' "${__ad_rc}"
    else
      __AGENTDECK_SI_HAS_EXEC=1
      __agentdeck_seed_history_once
      printf '\033]633;P;HasExplicitCmd=1\007'
      printf '\033]133;D\007'
    fi
    local __ad_pwd="${PWD// /%20}"
    printf '\033]7;file://%s%s\007' "${HOSTNAME:-localhost}" "${__ad_pwd}"
    return "${__ad_rc}"
  }

  __agentdeck_wrap_ps1() {
    __AGENTDECK_LAST_HLINE="$(HISTTIMEFORMAT='' builtin history 1 2>/dev/null || true)"
    case "${PS1:-}" in
      *'133;A'*) ;;
      *) PS1="\[\e]133;A\a\]${PS1}\[\e]133;B\a\]" ;;
    esac
  }

  if shopt -q promptvars; then
    PS0='$( __agentdeck_preexec )'"${PS0:-}"
  else
    PS0=$'\033]633;E;\007\033]133;C\007'"${PS0:-}"
  fi

  if [[ "$(declare -p PROMPT_COMMAND 2>/dev/null)" == "declare -a"* ]]; then
    PROMPT_COMMAND=(__agentdeck_precmd "${PROMPT_COMMAND[@]}" __agentdeck_wrap_ps1)
  elif [ -n "${PROMPT_COMMAND:-}" ]; then
    PROMPT_COMMAND="__agentdeck_precmd;${PROMPT_COMMAND};__agentdeck_wrap_ps1"
  else
    PROMPT_COMMAND="__agentdeck_precmd;__agentdeck_wrap_ps1"
  fi
fi
`

func wslShellIntegrationBootstrap() string {
	return `ad_sh="${SHELL:-}"
if [ -z "$ad_sh" ] && command -v getent >/dev/null 2>&1; then
  ad_sh="$(getent passwd "$(id -un)" 2>/dev/null | cut -d: -f7)"
fi
if [ -z "$ad_sh" ] || [ ! -x "$ad_sh" ]; then
  if [ -x /bin/bash ]; then ad_sh=/bin/bash; else ad_sh=/bin/sh; fi
fi
ad_uid="$(id -u 2>/dev/null || echo 0)"
case "${ad_sh##*/}" in
  bash)
    ad_rc="/tmp/agentdeck_shell_init_${ad_uid}.bash"
    ad_tmp="${ad_rc}.$$"
    if (umask 077 && cat > "$ad_tmp" <<'AGENTDECK_BASH_EOF'
if [ -r /etc/profile ]; then . /etc/profile; fi
if [ -r "$HOME/.bash_profile" ]; then . "$HOME/.bash_profile"
elif [ -r "$HOME/.bash_login" ]; then . "$HOME/.bash_login"
elif [ -r "$HOME/.profile" ]; then . "$HOME/.profile"
elif [ -r "$HOME/.bashrc" ]; then . "$HOME/.bashrc"
fi
if [ -z "${__AGENTDECK_SI_LOADED:-}" ]; then
  __AGENTDECK_SI_LOADED=1
  __AGENTDECK_SI_HAS_EXEC=0
  __AGENTDECK_LAST_HLINE=""
  __agentdeck_emit_633e() {
    local __ad_s="$1"
    local __ad_blen
    if [ -z "${__ad_s}" ]; then
      printf '\033]633;E;\007'
      return 0
    fi
    case "${__ad_s}" in
      ' '*|$'\t'*)
        printf '\033]633;E;\007'
        return 0
        ;;
    esac
    local LC_ALL=C
    __ad_blen="${#__ad_s}"
    if [ "${__ad_blen}" -gt 4096 ]; then
      printf '\033]633;E;\007'
      return 0
    fi
    __ad_s="${__ad_s//\\/\\\\}"
    __ad_s="${__ad_s//;/\\x3b}"
    __ad_s="${__ad_s//$'\n'/\\x0a}"
    __ad_s="${__ad_s//$'\r'/\\x0d}"
    if [ "${#__ad_s}" -gt 12288 ]; then
      printf '\033]633;E;\007'
      return 0
    fi
    printf '\033]633;E;%s\007' "${__ad_s}"
  }
  __agentdeck_seed_history_once() {
    if [ -n "${AGENT_DECK_HIST_SEED:-}" ]; then
      local __ad_seed="${AGENT_DECK_HIST_SEED}"
      unset AGENT_DECK_HIST_SEED
      if [[ "${__ad_seed}" == */hist_seeds/hist_seed_*_????????????????????????????????.txt && -f "${__ad_seed}" && ! -L "${__ad_seed}" && -r "${__ad_seed}" ]]; then
        builtin history -r "${__ad_seed}" 2>/dev/null || true
        command rm -f -- "${__ad_seed}" 2>/dev/null || true
      fi
    fi
  }

  __agentdeck_preexec() {
    local __ad_hline __ad_hcmd
    __ad_hline="$(HISTTIMEFORMAT='' builtin history 1 2>/dev/null || true)"
    if [[ -n "$__ad_hline" && "$__ad_hline" != "$__AGENTDECK_LAST_HLINE" ]]; then
      __ad_hcmd="${__ad_hline#"${__ad_hline%%[![:space:]]*}"}"
      __ad_hcmd="${__ad_hcmd#"${__ad_hcmd%%[[:space:]]*}"}"
      case "$__ad_hcmd" in
        '  '*) __ad_hcmd="${__ad_hcmd#  }" ;;
        '* '*) __ad_hcmd="${__ad_hcmd#\* }" ;;
        *) __ad_hcmd="" ;;
      esac
      __agentdeck_emit_633e "$__ad_hcmd"
    else
      printf '\033]633;E;\007'
    fi
    printf '\033]133;C\007'
  }

  __agentdeck_precmd() {
    local __ad_rc=$?
    if [ "${__AGENTDECK_SI_HAS_EXEC}" = "1" ]; then
      printf '\033]133;D;%s\007' "${__ad_rc}"
    else
      __AGENTDECK_SI_HAS_EXEC=1
      __agentdeck_seed_history_once
      printf '\033]633;P;HasExplicitCmd=1\007'
      printf '\033]133;D\007'
    fi
    local __ad_pwd="${PWD// /%20}"
    printf '\033]7;file://%s%s\007' "${HOSTNAME:-localhost}" "${__ad_pwd}"
    return "${__ad_rc}"
  }
  __agentdeck_wrap_ps1() {
    __AGENTDECK_LAST_HLINE="$(HISTTIMEFORMAT='' builtin history 1 2>/dev/null || true)"
    case "${PS1:-}" in
      *'133;A'*) ;;
      *) PS1="\[\e]133;A\a\]${PS1}\[\e]133;B\a\]" ;;
    esac
  }
  if shopt -q promptvars; then
    PS0='$( __agentdeck_preexec )'"${PS0:-}"
  else
    PS0=$'\033]633;E;\007\033]133;C\007'"${PS0:-}"
  fi
  if [[ "$(declare -p PROMPT_COMMAND 2>/dev/null)" == "declare -a"* ]]; then
    PROMPT_COMMAND=(__agentdeck_precmd "${PROMPT_COMMAND[@]}" __agentdeck_wrap_ps1)
  elif [ -n "${PROMPT_COMMAND:-}" ]; then
    PROMPT_COMMAND="__agentdeck_precmd;${PROMPT_COMMAND};__agentdeck_wrap_ps1"
  else
    PROMPT_COMMAND="__agentdeck_precmd;__agentdeck_wrap_ps1"
  fi
fi
AGENTDECK_BASH_EOF
    ) && mv -f "$ad_tmp" "$ad_rc" 2>/dev/null; then
      exec "$ad_sh" --rcfile "$ad_rc" -i
    fi
    rm -f "$ad_tmp" 2>/dev/null
    exec "$ad_sh" -l
    ;;
  zsh)
    ad_zd="/tmp/agentdeck_zdotdir_${ad_uid}"
    if (set -e
      umask 077
      mkdir -p "$ad_zd"
      cat > "$ad_zd/.zshenv.$$" <<'AGENTDECK_ZSHENV_EOF'
__ad_orig="${__AD_ORIG_ZDOTDIR:-$HOME}"
[ -r "$__ad_orig/.zshenv" ] && ZDOTDIR="$__ad_orig" . "$__ad_orig/.zshenv"
AGENTDECK_ZSHENV_EOF
      mv -f "$ad_zd/.zshenv.$$" "$ad_zd/.zshenv"
      cat > "$ad_zd/.zprofile.$$" <<'AGENTDECK_ZPROFILE_EOF'
__ad_orig="${__AD_ORIG_ZDOTDIR:-$HOME}"
[ -r "$__ad_orig/.zprofile" ] && ZDOTDIR="$__ad_orig" . "$__ad_orig/.zprofile"
AGENTDECK_ZPROFILE_EOF
      mv -f "$ad_zd/.zprofile.$$" "$ad_zd/.zprofile"
      cat > "$ad_zd/.zshrc.$$" <<'AGENTDECK_ZSHRC_EOF'
__ad_orig="${__AD_ORIG_ZDOTDIR:-$HOME}"
if [ -n "${__AD_ORIG_ZDOTDIR:-}" ]; then ZDOTDIR="$__AD_ORIG_ZDOTDIR"; else unset ZDOTDIR; fi
[ -r "$__ad_orig/.zshrc" ] && . "$__ad_orig/.zshrc"
if [ -z "${__AGENTDECK_SI_LOADED:-}" ]; then
  __AGENTDECK_SI_LOADED=1
  __AGENTDECK_SI_HAS_EXEC=0
  __AGENTDECK_OSC133_A=$'\e]133;A\a'
  __AGENTDECK_OSC133_B=$'\e]133;B\a'
  autoload -Uz add-zsh-hook 2>/dev/null || true
  __agentdeck_precmd() {
    local __ad_rc=$?
    if [ "${__AGENTDECK_SI_HAS_EXEC}" = "1" ]; then
      printf '\033]133;D;%s\007' "${__ad_rc}"
    else
      __AGENTDECK_SI_HAS_EXEC=1
      if [ -n "${AGENT_DECK_HIST_SEED:-}" ]; then
        local __ad_seed="${AGENT_DECK_HIST_SEED}"
        unset AGENT_DECK_HIST_SEED
        if [[ "${__ad_seed}" == */hist_seeds/hist_seed_*_????????????????????????????????.txt && -f "${__ad_seed}" && ! -L "${__ad_seed}" && -r "${__ad_seed}" ]]; then
          if [[ ! -o append_history && ! -o inc_append_history && ! -o inc_append_history_time && ! -o share_history ]]; then
            setopt APPEND_HISTORY
          fi
          local __ad_ztmp="${__ad_seed}.zsh"
          local __ad_l
          if fc -p "${__ad_ztmp}" 1000 1000 2>/dev/null; then
            while IFS= read -r __ad_l || [ -n "${__ad_l}" ]; do
              [ -n "${__ad_l}" ] && print -rs -- "${__ad_l}"
            done < "${__ad_seed}"
            fc -W "${__ad_ztmp}" 2>/dev/null || true
            fc -P 2>/dev/null || true
            fc -R "${__ad_ztmp}" 2>/dev/null || true
            command rm -f -- "${__ad_ztmp}" 2>/dev/null || true
          fi
          command rm -f -- "${__ad_seed}" 2>/dev/null || true
        fi
      fi
      printf '\033]633;P;HasExplicitCmd=1\007'
      printf '\033]133;D\007'
    fi
    printf '\033]7;file://%s%s\007' "${HOST:-localhost}" "${PWD// /%20}"
    case "${PROMPT:-}" in
      *'133;A'*) ;;
      *) PROMPT="%{${__AGENTDECK_OSC133_A}%}${PROMPT}%{${__AGENTDECK_OSC133_B}%}" ;;
    esac
  }
  __agentdeck_preexec() {
    setopt localoptions nomultibyte 2>/dev/null || true
    local __ad_s="$1"
    if [ -n "${__ad_s}" ] && [ "${#__ad_s}" -le 4096 ] && [[ "${__ad_s}" != [[:space:]]* ]]; then
      __ad_s="${__ad_s//\\/\\\\}"
      __ad_s="${__ad_s//;/\\x3b}"
      __ad_s="${__ad_s//$'\n'/\\x0a}"
      __ad_s="${__ad_s//$'\r'/\\x0d}"
      if [ "${#__ad_s}" -le 12288 ]; then
        printf '\033]633;E;%s\007' "${__ad_s}"
      else
        printf '\033]633;E;\007'
      fi
    else
      printf '\033]633;E;\007'
    fi
    printf '\033]133;C\007'
  }
  add-zsh-hook precmd __agentdeck_precmd 2>/dev/null || true
  add-zsh-hook preexec __agentdeck_preexec 2>/dev/null || true
fi
AGENTDECK_ZSHRC_EOF
      mv -f "$ad_zd/.zshrc.$$" "$ad_zd/.zshrc"
    ); then
      export __AD_ORIG_ZDOTDIR="${ZDOTDIR:-}"
      export ZDOTDIR="$ad_zd"
      exec "$ad_sh" -l
    fi
    rm -f "$ad_zd/.zshenv.$$" "$ad_zd/.zprofile.$$" "$ad_zd/.zshrc.$$" 2>/dev/null
    exec "$ad_sh" -l
    ;;
  *)
    exec "$ad_sh" -l
    ;;
esac`
}
