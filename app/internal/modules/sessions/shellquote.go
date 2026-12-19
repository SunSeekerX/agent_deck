package sessions

import (
	"strings"
	"unicode"

	"agent_deck/internal/core/env"
)

// SanitizeShellToken 清理可能破坏命令行边界的控制字符（CR/LF/NUL）
func SanitizeShellToken(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	var sb strings.Builder
	sb.Grow(len(s))
	for _, r := range s {
		if r == '\r' || r == '\n' || r == 0 || unicode.IsControl(r) {
			continue
		}
		sb.WriteRune(r)
	}
	return strings.TrimSpace(sb.String())
}

// IsSafeBareShellToken 判断参数是否仅含安全无歧义字面字符（不含空格、引号、反斜杠或任何 Shell 元字符）
func IsSafeBareShellToken(s string) bool {
	if s == "" || strings.HasPrefix(s, "-") {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			continue
		}
		switch c {
		case '.', '_', '-', ':', '@', '/':
			continue
		default:
			return false
		}
	}
	return true
}

// QuoteShellArg 按目标执行环境（WSL/SSH 用 POSIX Bash 单引号，Windows 用 PowerShell 单引号）安全转义单个命令行参数
func QuoteShellArg(env envscan.Environment, raw string) string {
	clean := SanitizeShellToken(raw)
	if clean == "" {
		return "''"
	}
	if IsSafeBareShellToken(clean) {
		return clean
	}
	if env.Kind == envscan.KindWSL || env.Kind == envscan.KindSSH || env.Kind == envscan.KindLinux || env.Kind == envscan.KindDarwin {
		return "'" + strings.ReplaceAll(clean, "'", `'\''`) + "'"
	}
	// Windows 终端默认走 PowerShell，单引号内不做变量/子表达式展开，单引号本身双写转义
	return "'" + strings.ReplaceAll(clean, "'", "''") + "'"
}

// inferEnvFromMeta 在仅持有缓存元数据（如 SQLite 迁移/冷启动读取）时推断目标环境类别，用于构造正确的 Shell 转义策略
func inferEnvFromMeta(m SessionMeta) envscan.Environment {
	lowerID := strings.ToLower(strings.TrimSpace(m.EnvID))
	kind := envscan.KindWindows
	switch {
	case strings.HasPrefix(lowerID, "wsl:") || strings.HasPrefix(lowerID, "wsl-") || lowerID == "wsl" || envscan.IsWSLPath(m.SourcePath):
		kind = envscan.KindWSL
	case strings.HasPrefix(lowerID, "ssh:") || strings.HasPrefix(lowerID, "ssh-"):
		kind = envscan.KindSSH
	case strings.HasPrefix(lowerID, "linux"):
		kind = envscan.KindLinux
	case strings.HasPrefix(lowerID, "darwin") || strings.HasPrefix(lowerID, "macos"):
		kind = envscan.KindDarwin
	}
	return envscan.Environment{
		ID:    m.EnvID,
		Label: m.EnvLabel,
		Kind:  kind,
	}
}

// BuildSafeResumeCommand 根据环境与会话元数据重建当前版本的安全恢复命令，彻底消除历史缓存中的旧格式、未转义参数与 WSL UNC 路径残留
func BuildSafeResumeCommand(env envscan.Environment, m SessionMeta) string {
	if env.Kind == "" {
		env = inferEnvFromMeta(m)
	}
	sid := SanitizeShellToken(m.SessionID)
	switch m.AgentID {
	case claudeAgentID:
		if sid == "" {
			return ""
		}
		return "claude --resume " + QuoteShellArg(env, sid)
	case codexAgentID:
		if sid == "" {
			return ""
		}
		return "codex resume " + QuoteShellArg(env, sid)
	case geminiAgentID:
		if sid == "" {
			return ""
		}
		return "gemini --resume " + QuoteShellArg(env, sid)
	case grokAgentID, "grokbuild":
		if sid == "" {
			return ""
		}
		return "grok --resume " + QuoteShellArg(env, sid)
	case opencodeAgentID:
		if sid == "" {
			return ""
		}
		return "opencode -s " + QuoteShellArg(env, sid)
	case kiroAgentID:
		// 仅 Kiro CLI 会话支持命令行恢复；IDE 会话留空
		isCLI := m.Format == "kiro-cli-json" || m.Format == "kiro-cli-jsonl"
		if !isCLI {
			normSrc := strings.ToLower(strings.ReplaceAll(m.SourcePath, "\\", "/"))
			if strings.Contains(normSrc, "/.kiro/sessions/cli/") || strings.HasPrefix(strings.TrimSpace(m.ResumeCommand), "kiro-cli ") {
				isCLI = true
			}
		}
		if !isCLI {
			return ""
		}
		if sid != "" {
			return "kiro-cli chat --resume-id " + QuoteShellArg(env, sid)
		}
		return "kiro-cli chat --resume"
	case "copilot":
		if sid == "" {
			return ""
		}
		return "copilot --resume " + QuoteShellArg(env, sid)
	case "pi":
		src := strings.TrimSpace(m.SourcePath)
		if src == "" {
			return ""
		}
		return "pi --session " + QuoteShellArg(env, WSLPathForCommand(env, src))
	case "omp":
		src := strings.TrimSpace(m.SourcePath)
		if src == "" {
			return ""
		}
		return "omp --resume " + QuoteShellArg(env, WSLPathForCommand(env, src))
	case "kimi":
		if sid == "" {
			return ""
		}
		return "kimi --session " + QuoteShellArg(env, sid)
	case "goose":
		if sid == "" {
			return ""
		}
		return "goose session --resume --session-id " + QuoteShellArg(env, sid)
	case "kilo_cli":
		if sid == "" {
			return ""
		}
		return "kilo -s " + QuoteShellArg(env, sid)
	case "mimo_code":
		if sid == "" {
			return ""
		}
		return "mimo -s " + QuoteShellArg(env, sid)
	case "zcode", "zcode_cli":
		if sid == "" {
			return ""
		}
		return "zcode --resume " + QuoteShellArg(env, sid)
	case "qwen_code":
		if sid == "" {
			return ""
		}
		return "qwen --resume " + QuoteShellArg(env, sid)
	case "crush":
		if sid == "" {
			return ""
		}
		return "crush --session " + QuoteShellArg(env, sid)
	case "mistral_vibe":
		if sid == "" {
			return ""
		}
		return "vibe --resume " + QuoteShellArg(env, sid)
	case "dsh":
		if sid == "" {
			return ""
		}
		return "dsh tui --resume " + QuoteShellArg(env, sid)
	case antigravityAgentID, "antigravity_cli":
		if sid == "" {
			return ""
		}
		return "agy --conversation " + QuoteShellArg(env, sid)
	case cursorAgentID, "cline", "roo", "kilocode", "hermes", "openclaw", "aider", "continue", "mcode", "zed":
		return ""
	default:
		return strings.TrimSpace(m.ResumeCommand)
	}
}

// WSLPathForCommand 在 WSL 环境下将 Windows UNC 路径（\\wsl.localhost\<distro>\... 或 \\wsl$\<distro>\...）转换为 Linux 内部路径
func WSLPathForCommand(env envscan.Environment, rawPath string) string {
	p := strings.TrimSpace(rawPath)
	if env.Kind != envscan.KindWSL || p == "" {
		return p
	}
	norm := strings.ReplaceAll(p, "\\", "/")
	lower := strings.ToLower(norm)
	for _, prefix := range []string{"//wsl.localhost/", "//wsl$/"} {
		if strings.HasPrefix(lower, prefix) {
			rest := norm[len(prefix):]
			slash := strings.IndexByte(rest, '/')
			if slash < 0 {
				return "/"
			}
			linuxPath := rest[slash:]
			if !strings.HasPrefix(linuxPath, "/") {
				linuxPath = "/" + linuxPath
			}
			return linuxPath
		}
	}
	return p
}
