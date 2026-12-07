package registry

import (
	"fmt"
	"net/url"
	"strings"

	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/i18n"
)

// ExternalWTOptions 描述向外部 Windows Terminal（或系统终端）弹出/联动启动的参数
type ExternalWTOptions struct {
	Title       string
	WorkDir     string
	Command     string
	WTProfile   string
	ReuseWindow bool   // true 时传 -w agent_deck 复用专属 Windows Terminal 窗口
	SplitMode   string // ""(new-tab) | "horizontal"(左右) | "vertical"(上下)
	IsWSL       bool
	Distro      string
	Env         envscan.Environment
	LaunchArgs  []string
	LaunchDir   string
	ProcessEnv  []string // 非空时覆盖外部终端子进程环境（用于脱敏环境启动）
}

// EvaluateReload 结合 Agent 规格与实时进程运行态，评估配置变更后的生效方式与界面引导
func EvaluateReload(agent DiscoveredAgent) ReloadResult {
	kind := agent.Spec.ReloadKind
	if kind == "" {
		kind = ReloadManual
	}
	hint := strings.TrimSpace(i18n.Lookup("t_registry_agent_"+agent.Spec.ID+"_reload_hint", agent.Spec.ReloadHint))
	cmd := strings.TrimSpace(agent.Spec.CLICommand)
	if cmd == "" && agent.CustomEntry != nil {
		cmd = strings.TrimSpace(agent.CustomEntry.ReloadCommand)
	}

	switch kind {
	case ReloadHot:
		if hint == "" {
			hint = i18n.T("t_err_reload_hot_default_hint")
		}
		return ReloadResult{
			Kind:         ReloadHot,
			ActionLabel:  i18n.T("t_err_reload_action_hot"),
			Message:      hint,
			Command:      cmd,
			NeedsConfirm: false,
		}

	case ReloadCLIRestart:
		if agent.Running {
			msg := i18n.Tf("t_err_reload_cli_running_msg", i18n.Args{"name": agent.Spec.Name})
			if hint != "" {
				msg = i18n.Tf("t_err_reload_cli_running_msg_with_hint", i18n.Args{"name": agent.Spec.Name, "hint": hint})
			}
			return ReloadResult{
				Kind:         ReloadCLIRestart,
				ActionLabel:  i18n.T("t_err_reload_action_open_new_session"),
				Message:      msg,
				Command:      cmd,
				NeedsConfirm: false,
			}
		}
		if hint == "" {
			hint = i18n.Tf("t_err_reload_cli_idle_hint", i18n.Args{"name": agent.Spec.Name})
		}
		return ReloadResult{
			Kind:         ReloadCLIRestart,
			ActionLabel:  i18n.T("t_err_reload_action_launch_terminal"),
			Message:      hint,
			Command:      cmd,
			NeedsConfirm: false,
		}

	case ReloadAppRestart:
		if agent.Running {
			return ReloadResult{
				Kind:         ReloadAppRestart,
				ActionLabel:  i18n.T("t_err_reload_action_restart_app"),
				Message:      i18n.Tf("t_err_reload_app_running_msg", i18n.Args{"name": agent.Spec.Name}),
				Command:      cmd,
				NeedsConfirm: true,
			}
		}
		if hint == "" {
			hint = i18n.Tf("t_err_reload_app_idle_hint", i18n.Args{"name": agent.Spec.Name})
		}
		return ReloadResult{
			Kind:         ReloadAppRestart,
			ActionLabel:  i18n.T("t_err_reload_action_saved_pending"),
			Message:      hint,
			Command:      cmd,
			NeedsConfirm: false,
		}

	default:
		if hint == "" {
			hint = i18n.T("t_err_reload_manual_default_hint")
		}
		return ReloadResult{
			Kind:         ReloadManual,
			ActionLabel:  i18n.T("t_err_reload_action_manual"),
			Message:      hint,
			Command:      cmd,
			NeedsConfirm: false,
		}
	}
}

// normalizeProcessName 统一进程名为小写（保留原名与去除 .exe 两种形态便于匹配）
func normalizeProcessName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// escapePowerShellSingleQuoted 按 PowerShell 单引号字面量规则转义路径与参数
func escapePowerShellSingleQuoted(s string) string {
	quoted := QuotePowerShellLiteral(s)
	return quoted[1 : len(quoted)-1]
}

func validateExternalURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	u, err := url.Parse(s)
	if err != nil || u == nil || u.Host == "" || strings.ContainsAny(s, "\x00\r\n\t\"") {
		return "", fmt.Errorf("invalid external URL")
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "ms-windows-store":
		return u.String(), nil
	default:
		return "", fmt.Errorf("unsupported external URL scheme: %s", u.Scheme)
	}
}

// escapePOSIXSingleQuoted 按 POSIX sh/bash 单引号字面量规则安全转义字符串
func escapePOSIXSingleQuoted(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
