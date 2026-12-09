//go:build windows

package codews

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"syscall"

	envscan "agent_deck/internal/core/env"
	"golang.org/x/sys/windows"
)

const wslContentSearchScript = `q="$1"; cs="$2"; rx="$3"; ww="$4"; maxb="$5"; shift 5
if command -v rg >/dev/null 2>&1; then
  printf '__AD_TOOL__:rg\n'
  n="$#"
  i=0
  while [ "$i" -lt "$n" ]; do
    ext="$1"; shift
    set -- "$@" --iglob "*$ext"
    i=$((i + 1))
  done
  if [ "$cs" = "0" ]; then set -- -i "$@"; fi
  if [ "$rx" = "0" ]; then set -- -F "$@"; fi
  if [ "$ww" = "1" ]; then set -- -w "$@"; fi
  exec rg --vimgrep --no-heading --color=never --no-ignore --hidden --max-filesize "$maxb" \
    -g '!.git' -g '!node_modules' -g '!.pnpm-store' -g '!dist' -g '!build' -g '!out' \
    -g '!target' -g '!vendor' -g '!.next' -g '!.nuxt' -g '!.vite' -g '!__pycache__' \
    -g '!.venv' -g '!venv' -g '!.idea' -g '!.agent_tmp' -g '!coverage' -g '!.turbo' -g '!.cache' \
    "$@" -- "$q" .
fi
if git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  printf '__AD_TOOL__:git\n'
  n="$#"
  if [ "$n" -gt 0 ]; then
    i=0
    while [ "$i" -lt "$n" ]; do
      ext="$1"; shift
      set -- "$@" ":(icase)*$ext"
      i=$((i + 1))
    done
  else
    set -- .
  fi
  wflag=""
  if [ "$ww" = "1" ]; then wflag="-w"; fi
  if [ "$cs" = "0" ]; then
    if [ "$rx" = "0" ]; then
      exec git -c core.quotepath=false grep -n -I --no-color --untracked -i -F $wflag -e "$q" -- "$@"
    else
      exec git -c core.quotepath=false grep -n -I --no-color --untracked -i -E $wflag -e "$q" -- "$@"
    fi
  else
    if [ "$rx" = "0" ]; then
      exec git -c core.quotepath=false grep -n -I --no-color --untracked -F $wflag -e "$q" -- "$@"
    else
      exec git -c core.quotepath=false grep -n -I --no-color --untracked -E $wflag -e "$q" -- "$@"
    fi
  fi
fi
printf '__AD_TOOL__:grep\n'
n="$#"
i=0
while [ "$i" -lt "$n" ]; do
  ext="$1"; shift
  set -- "$@" --include="*$ext"
  i=$((i + 1))
done
if [ "$cs" = "0" ]; then set -- -i "$@"; fi
if [ "$rx" = "0" ]; then set -- -F "$@"; else set -- -E "$@"; fi
if [ "$ww" = "1" ]; then set -- -w "$@"; fi
exec grep -rnI --color=never \
  --exclude-dir=.git --exclude-dir=node_modules --exclude-dir=.pnpm-store \
  --exclude-dir=dist --exclude-dir=build --exclude-dir=out --exclude-dir=target \
  --exclude-dir=vendor --exclude-dir=.next --exclude-dir=.nuxt --exclude-dir=.vite \
  --exclude-dir=__pycache__ --exclude-dir=.venv --exclude-dir=venv \
  --exclude-dir=.idea --exclude-dir=.agent_tmp --exclude-dir=coverage \
  --exclude-dir=.turbo --exclude-dir=.cache \
  "$@" -e "$q" -- .`

const wslCollectFilesScript = `if git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  exec git -c core.quotepath=false ls-files -co --exclude-standard
fi
exec find . \( -name .git -o -name node_modules -o -name .pnpm-store -o -name dist -o -name build -o -name out -o -name target -o -name vendor -o -name .next -o -name .nuxt -o -name .vite -o -name __pycache__ -o -name .venv -o -name venv -o -name .idea -o -name .agent_tmp -o -name coverage -o -name .turbo -o -name .cache \) -prune -o -type f -print`

func isSafeWSLDistroName(distro string) bool {
	if distro == "" || len(distro) > 128 || strings.HasPrefix(distro, "-") {
		return false
	}
	for _, r := range distro {
		if r <= 0x20 || r == 0x7f {
			return false
		}
		switch r {
		case '&', '|', '<', '>', '^', ';', '"', '\'', '`', '$', '%', '!', '(', ')', '/', '\\':
			return false
		}
	}
	return true
}

func isSafeSearchExt(ext string) bool {
	if ext == "" || len(ext) > 32 || ext[0] != '.' {
		return false
	}
	for i := 1; i < len(ext); i++ {
		c := ext[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '+' || c == '-') {
			return false
		}
	}
	return true
}

func searchFolderContentWSL(
	ctx context.Context,
	folderIdx int,
	folder WorkspaceFolder,
	opts ContentSearchOptions,
	matcher *contentLineMatcher,
	extFilter map[string]bool,
	excludePatterns []contentSearchExcludePattern,
	maxResults int,
	maxFileBytes int64,
) (hits []indexedContentHit, filesScanned int, truncated bool, ok bool) {
	distro, unixRoot, isWSL := envscan.ToWSLUnixPath(folder.Path)
	if !isWSL || unixRoot == "" || strings.ContainsAny(unixRoot, "\x00\r\n") {
		return nil, 0, false, false
	}
	if distro != "" && !isSafeWSLDistroName(distro) {
		return nil, 0, false, false
	}
	if opts.Query == "" || strings.ContainsAny(opts.Query, "\x00\r\n") {
		return nil, 0, false, false
	}

	var exts []string
	if len(extFilter) > 0 {
		exts = make([]string, 0, len(extFilter))
		for ext := range extFilter {
			if !isSafeSearchExt(ext) {
				return nil, 0, false, false
			}
			exts = append(exts, ext)
		}
		sort.Strings(exts)
	}

	csFlag := "0"
	if opts.CaseSensitive {
		csFlag = "1"
	}
	rxFlag := "0"
	if opts.UseRegex {
		rxFlag = "1"
	}
	wwFlag := "0"
	if opts.WholeWord && isPureASCII(opts.Query) {
		wwFlag = "1"
	}

	subCtx, subCancel := context.WithCancel(ctx)
	defer subCancel()

	args := make([]string, 0, 15+len(exts))
	if distro != "" {
		args = append(args, "-d", distro)
	}
	args = append(args, "--cd", unixRoot, "--", "env", "LC_ALL=C", "sh", "-c", wslContentSearchScript, "_",
		opts.Query, csFlag, rxFlag, wwFlag, strconv.FormatInt(maxFileBytes, 10))
	args = append(args, exts...)

	cmd := exec.CommandContext(subCtx, "wsl.exe", args...)
	cmd.Stdin = nil
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, 0, false, false
	}
	if err := cmd.Start(); err != nil {
		return nil, 0, false, false
	}

	hits, filesScanned, truncated, sawHeader := parseWSLContentSearchStream(
		stdout,
		folderIdx,
		folder,
		matcher,
		extFilter,
		excludePatterns,
		maxResults,
		subCancel,
	)
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return hits, filesScanned, truncated, true
	}
	if truncated {
		return hits, filesScanned, true, true
	}
	if !sawHeader {
		return nil, 0, false, false
	}
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) && exitErr.ExitCode() == 1 {
			// rg / git grep / grep exit with 1 when zero matches are found.
			return hits, filesScanned, false, true
		}
		return nil, 0, false, false
	}
	return hits, filesScanned, false, true
}

func collectWorkspaceFilesWSL(ctx context.Context, folder WorkspaceFolder, maxPerFolder int) ([]FileSearchHit, bool) {
	distro, unixRoot, isWSL := envscan.ToWSLUnixPath(folder.Path)
	if !isWSL || unixRoot == "" || strings.ContainsAny(unixRoot, "\x00\r\n") {
		return nil, false
	}
	if distro != "" && !isSafeWSLDistroName(distro) {
		return nil, false
	}

	subCtx, subCancel := context.WithCancel(ctx)
	defer subCancel()

	args := make([]string, 0, 10)
	if distro != "" {
		args = append(args, "-d", distro)
	}
	args = append(args, "--cd", unixRoot, "--", "env", "LC_ALL=C", "sh", "-c", wslCollectFilesScript, "_")

	cmd := exec.CommandContext(subCtx, "wsl.exe", args...)
	cmd.Stdin = nil
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false
	}
	if err := cmd.Start(); err != nil {
		return nil, false
	}

	hits, hitCap := parseWSLCollectedFilesStream(stdout, folder, maxPerFolder, subCancel)
	waitErr := cmd.Wait()
	if ctx.Err() != nil || hitCap {
		return hits, true
	}
	if waitErr != nil {
		return nil, false
	}
	return hits, true
}
