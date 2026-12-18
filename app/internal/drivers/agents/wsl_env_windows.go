//go:build windows

package registry

import (
	"context"
	"strings"
	"time"

	"agent_deck/internal/core/env"
)

// probeLiveWSLEnv 仅针对真实 Windows->WSL UNC 环境执行一次有界登录 shell env 采样（受 Win32 Job Object 约束）
func probeLiveWSLEnv(env envscan.Environment) map[string]string {
	return probeLiveWSLEnvCtx(context.Background(), env)
}

func probeLiveWSLEnvCtx(ctx context.Context, env envscan.Environment) map[string]string {
	if env.Kind != envscan.KindWSL || strings.TrimSpace(env.Distro) == "" || wslUNCRootFromHome(env.HomeDir) == "" {
		return nil
	}
	user := extractWSLUser(env)
	if user == "" {
		return nil
	}
	exe, err := resolveSystemWSLExecutable()
	if err != nil {
		return nil
	}
	raw, err := runHiddenCmdInJob(ctx, 6*time.Second, wslEnvironmentScript(""), exe, "-d", env.Distro, "-u", user, "--cd", "~", "-e", "/bin/sh", "-s")
	if err != nil {
		return nil
	}
	return parseWSLEnvSnapshot(raw)
}

func wslEnvironmentScript(shell string) string {
	header := "user_shell=" + shSingleQuote(shell) + "\n"
	if shell == "" {
		header = `user_shell=$(getent passwd "$(id -u)" | cut -d: -f7)
`
	}
	return header + `[ -x "$user_shell" ] || user_shell=/bin/sh
exec setsid -w timeout -k 1 4 "$user_shell" -lic 'printf "AGENT_DECK_ENV_BEGIN\000"; /usr/bin/env -0; printf "AGENT_DECK_ENV_END\000"' </dev/null
`
}

func parseWSLEnvSnapshot(raw string) map[string]string {
	const begin = "AGENT_DECK_ENV_BEGIN\x00"
	const end = "AGENT_DECK_ENV_END\x00"
	_, raw, found := strings.Cut(raw, begin)
	if !found {
		return nil
	}
	raw, _, found = strings.Cut(raw, end)
	if !found {
		return nil
	}
	out := make(map[string]string)
	for _, field := range strings.Split(raw, "\x00") {
		key, value, ok := strings.Cut(field, "=")
		if ok && shellEnvKeyRe.MatchString(key) {
			out[key] = value
		}
	}
	return out
}
