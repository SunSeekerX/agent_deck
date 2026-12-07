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
if command -v python3 >/dev/null 2>&1; then
  exec python3 -c '
import base64, os, subprocess, sys
uid_s = str(os.getuid())
targets = {"codex","claude","node","code","code-insiders","cursor","bash","sh","dash","zsh","fish","pwsh"}
out = sys.stdout.buffer
def rd(p):
    with open(p, "rb") as f:
        return f.read()
boot_id = rd("/proc/sys/kernel/random/boot_id").decode("utf-8", "replace").strip()
boot_time = ""
for ln in rd("/proc/stat").decode("utf-8", "replace").splitlines():
    if ln.startswith("btime "):
        ps = ln.split()
        if len(ps) >= 2:
            boot_time = ps[1]
        break
hz = str(os.sysconf("SC_CLK_TCK"))
out.write(("AGENT_DECK_RELOAD_V1\0" + boot_id + "\0" + boot_time + "\0" + hz + "\0").encode("utf-8"))
for d in os.listdir("/proc"):
    if not d.isdigit():
        continue
    base = "/proc/" + d
    try:
        name = rd(base + "/comm").decode("utf-8", "replace").splitlines()[0]
    except Exception:
        continue
    try:
        st_lines = rd(base + "/status").decode("utf-8", "replace").splitlines()
    except Exception:
        continue
    owner_ok = False
    for ln in st_lines:
        if ln.startswith("Uid:"):
            ps = ln.split()
            if len(ps) >= 3 and ps[1] == uid_s and ps[2] == uid_s:
                owner_ok = True
            break
    if not owner_ok:
        continue
    try:
        exe = os.readlink(base + "/exe")
    except Exception:
        exe = ""
    if exe:
        name = exe.rsplit("/", 1)[-1]
        if name.endswith(" (deleted)"):
            name = name[:-10]
    if name not in targets:
        continue
    try:
        before = rd(base + "/stat").decode("utf-8", "replace").rstrip("\r\n")
    except Exception:
        continue
    try:
        command = base64.b64encode(rd(base + "/cmdline")).decode("ascii")
    except Exception:
        command = ""
    try:
        fd1 = os.readlink(base + "/fd/1")
    except Exception:
        fd1 = ""
    if fd1.startswith("pipe:") or fd1.startswith("socket:"):
        output_kind = "pipe"
    elif fd1 == "":
        output_kind = "unknown"
    elif fd1.startswith("/dev/pts/") or fd1.startswith("/dev/tty"):
        output_kind = "terminal"
    else:
        output_kind = "file"
    origin = ""
    if name == "claude":
        try:
            if b"CLAUDE_CODE_ENTRYPOINT=claude-vscode" in rd(base + "/environ").split(b"\0"):
                origin = "claude-vscode"
        except Exception:
            origin = ""
    started = ""
    if name == "codex":
        try:
            started = subprocess.check_output(["ps", "-o", "lstart=", "-p", d], stderr=subprocess.DEVNULL).decode("utf-8", "replace").strip()
        except Exception:
            started = ""
    try:
        after = rd(base + "/stat").decode("utf-8", "replace").rstrip("\r\n")
    except Exception:
        continue
    rec = "P\0" + d + "\0" + name + "\0" + exe + "\0" + before + "\0" + command + "\0" + started + "\0" + after + "\0" + output_kind + "\0" + origin + "\0"
    out.write(rec.encode("utf-8", "surrogateescape"))
out.write(b"AGENT_DECK_RELOAD_END\0")
out.flush()
'
fi
uid=$(id -u)
IFS= read -r boot_id < /proc/sys/kernel/random/boot_id
boot_time=''
while read -r k v _; do
  if [ "$k" = 'btime' ]; then
    boot_time=$v
    break
  fi
done < /proc/stat
hz=$(getconf CLK_TCK)
printf 'AGENT_DECK_RELOAD_V1\000%s\000%s\000%s\000' "$boot_id" "$boot_time" "$hz"
for directory in /proc/[0-9]*; do
  name=''
  IFS= read -r name < "$directory/comm" 2>/dev/null || continue
  owner=''
  while read -r k u1 u2 _; do
    if [ "$k" = 'Uid:' ]; then
      owner="$u1:$u2"
      break
    fi
  done < "$directory/status" 2>/dev/null || continue
  [ "$owner" = "$uid:$uid" ] || continue
  exe=$(readlink "$directory/exe" 2>/dev/null) || exe=''
  if [ -n "$exe" ]; then name=${exe##*/}; name=${name%' (deleted)'}; fi
  case "$name" in codex|claude|node|code|code-insiders|cursor|bash|sh|dash|zsh|fish|pwsh) ;; *) continue ;; esac
  pid=${directory##*/}
  IFS= read -r before < "$directory/stat" 2>/dev/null || continue
  command=$(base64 2>/dev/null < "$directory/cmdline") || command=''
  output=$(readlink "$directory/fd/1" 2>/dev/null) || output=''
  case "$output" in pipe:*|socket:*) output_kind=pipe ;; '') output_kind=unknown ;; /dev/pts/*|/dev/tty*) output_kind=terminal ;; *) output_kind=file ;; esac
  origin=''
  if [ "$name" = claude ]; then origin=$(grep -azm1 '^CLAUDE_CODE_ENTRYPOINT=claude-vscode$' "$directory/environ" 2>/dev/null | tr -d '\000') || origin=''; fi
  [ "$origin" != 'CLAUDE_CODE_ENTRYPOINT=claude-vscode' ] || origin=claude-vscode
  started=''
  case "$name" in codex) started=$(ps -o lstart= -p "$pid" 2>/dev/null) || started='' ;; esac
  IFS= read -r after < "$directory/stat" 2>/dev/null || continue
  printf 'P\000%s\000%s\000%s\000%s\000%s\000%s\000%s\000%s\000%s\000' "$pid" "$name" "$exe" "$before" "$command" "$started" "$after" "$output_kind" "$origin"
done
printf 'AGENT_DECK_RELOAD_END\000'
`
