//go:build windows

package registry

import (
	"context"
	"fmt"
	"strings"
	"time"

	envscan "agent_deck/internal/core/env"
)

var runWSLReloadProbe = runHiddenCmdInJob

func listWSLReloadProcesses(env envscan.Environment) ([]ProcessRecord, error) {
	if strings.TrimSpace(env.Distro) == "" || strings.TrimSpace(env.HomeDir) == "" || extractWSLUser(env) == "" {
		return nil, fmt.Errorf("incomplete WSL distribution or user identity")
	}
	args := []string{"-d", env.Distro, "-u", extractWSLUser(env), "-e", "/bin/sh", "-s"}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	// Linux timeout 同时限制 WSL 内部后代；Windows Job Object 回收本次 wsl.exe。
	script := "exec setsid -w timeout -k 1 5 /bin/sh -c " + shSingleQuote(wslReloadProcessScript) + " </dev/null\n"
	raw, err := runWSLReloadProbe(ctx, 8*time.Second, script, "wsl.exe", args...)
	if err != nil {
		return nil, fmt.Errorf("WSL process inspection failed: %w", err)
	}
	return parseWSLReloadSnapshot(raw)
}

const wslReloadProcessScript = `set -eu
uid=$(id -u)
boot_id=$(cat /proc/sys/kernel/random/boot_id)
boot_time=$(awk '$1 == "btime" { print $2; exit }' /proc/stat)
hz=$(getconf CLK_TCK)
printf 'AGENT_DECK_RELOAD_V1\000%s\000%s\000%s\000' "$boot_id" "$boot_time" "$hz"
for directory in /proc/[0-9]*; do
  name=''
  IFS= read -r name 2>/dev/null < "$directory/comm" || continue
  owner=$(awk '$1 == "Uid:" {print $2 ":" $3; exit}' "$directory/status" 2>/dev/null) || continue
  [ "$owner" = "$uid:$uid" ] || continue
  exe=$(readlink "$directory/exe" 2>/dev/null) || exe=''
  if [ -n "$exe" ]; then name=${exe##*/}; name=${name%' (deleted)'}; fi
  case "$name" in codex|claude|node|code|code-insiders|cursor|bash|sh|dash|zsh|fish|pwsh) ;; *) continue ;; esac
  pid=${directory##*/}
  before=$(cat "$directory/stat" 2>/dev/null) || continue
  command=$(base64 2>/dev/null < "$directory/cmdline") || command=''
  output=$(readlink "$directory/fd/1" 2>/dev/null) || output=''
  case "$output" in pipe:*|socket:*) output_kind=pipe ;; '') output_kind=unknown ;; /dev/pts/*|/dev/tty*) output_kind=terminal ;; *) output_kind=file ;; esac
  origin=''
  if [ "$name" = claude ]; then origin=$(grep -azm1 '^CLAUDE_CODE_ENTRYPOINT=claude-vscode$' "$directory/environ" 2>/dev/null | tr -d '\000') || origin=''; fi
  [ "$origin" != 'CLAUDE_CODE_ENTRYPOINT=claude-vscode' ] || origin=claude-vscode
  started=''
  case "$name" in codex) started=$(ps -o lstart= -p "$pid" 2>/dev/null) || started='' ;; esac
  after=$(cat "$directory/stat" 2>/dev/null) || continue
  printf 'P\000%s\000%s\000%s\000%s\000%s\000%s\000%s\000%s\000%s\000' "$pid" "$name" "$exe" "$before" "$command" "$started" "$after" "$output_kind" "$origin"
done
printf 'AGENT_DECK_RELOAD_END\000'
`
