//go:build windows

package disklens

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"path"
	"strconv"
	"strings"
	"syscall"
	"time"

	"agent_deck/internal/modules/disk_lens/wslhelper"
)

// ScanWSL 使用内嵌的纯 Go 静态 Linux 扫描器在 WSL 内部原地并发执行 getdents64+statx 极速扫盘（规避 9P 跨 VM 慢速协议），
// 若遇不支持架构或只读环境则平滑降级为单进程 POSIX 探测，并同步关联宿主机 ext4.vhdx 真实物理占用与 ext4 卷级已用差值。
func ScanWSL(ctx context.Context, target ScanTarget, opts ScanOptions) (*ScanTree, error) {
	if strings.TrimSpace(target.Distro) == "" {
		return nil, errors.New("missing WSL distro name")
	}
	rootPath := target.Path
	if rootPath == "" {
		rootPath = "/"
	}
	target.Path = path.Clean(rootPath)

	tree, _, _, err := scanWSLWithEmbeddedHelper(ctx, target, opts)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		fbTree, fbErr := scanWSLFallbackPOSIX(ctx, target, opts)
		if fbErr != nil {
			return nil, fmt.Errorf("WSL scan failed (helper: %v; fallback: %v)", err, fbErr)
		}
		fbTree.Warnings = append(fbTree.Warnings, "WSL helper fallback: "+err.Error())
		tree = fbTree
		if tot, used, available, ok := queryWSLRootCapacity(target.Distro); ok {
			tree.Target.TotalBytes, tree.Target.UsedBytes, tree.Target.FreeBytes = tot, used, available
		}
	}

	if target.VHDXPath != "" || target.VHDXPhysical > 0 {
		if target.VHDXPath != "" {
			if allocated, err := queryFileAllocatedSize(target.VHDXPath); err == nil {
				tree.Target.VHDXPhysical = allocated
			}
		}
		tree.VHDX = &VHDXSummary{Distro: target.Distro, VHDXPath: target.VHDXPath}
		tree.RefreshVHDXSummary()
	}

	return tree, nil
}

func scanWSLWithEmbeddedHelper(ctx context.Context, target ScanTarget, opts ScanOptions) (*ScanTree, int64, int64, error) {
	elfBytes, hashID, err := wslhelper.LinuxAMD64Binary()
	if err != nil {
		return nil, 0, 0, err
	}
	fullSum := sha256.Sum256(elfBytes)
	fullHex := hex.EncodeToString(fullSum[:])

	// 1. 部署至当前 WSL 用户私有 0700 目录（严禁直接信任全局可写 /tmp），并在复用前严格核验：普通文件 + 非符号链接 + 当前用户所有 + SHA256 精确一致
	prepareScript := `
set -eu
[ "$(uname -m)" = "x86_64" ] || exit 2
hash_id="$1"
want_sha="$2"
base="${XDG_CACHE_HOME:-$HOME/.cache}"
if [ -z "$HOME" ] || [ ! -d "$HOME" ]; then
  base=$(mktemp -d)
  chmod 700 "$base"
  echo "$base/diskscan_$hash_id"
  exit 10
fi
dir="$base/agent_deck"
mkdir -p "$dir"
[ -d "$dir" ] && [ ! -L "$dir" ] && [ -O "$dir" ] || exit 3
chmod 700 "$dir"
bin="$dir/diskscan_$hash_id"
if [ -f "$bin" ] && [ ! -L "$bin" ] && [ -O "$bin" ] && [ -x "$bin" ]; then
  if command -v sha256sum >/dev/null 2>&1; then
    got=$(sha256sum -- "$bin" | awk '{print $1}')
    if [ "$got" = "$want_sha" ]; then
      printf '%s\n' "$bin"
      exit 0
    fi
  fi
fi
printf '%s\n' "$bin"
exit 10
`
	prepCmd := exec.CommandContext(ctx, "wsl.exe", "-d", target.Distro, "-e", "sh", "-c", prepareScript, "_", hashID, fullHex)
	hideWinConsole(prepCmd)
	var prepOut, prepErr bytes.Buffer
	prepCmd.Stdout = &prepOut
	prepCmd.Stderr = &prepErr
	pErr := prepCmd.Run()
	remoteBin := strings.TrimSpace(prepOut.String())

	needDeploy := false
	if pErr != nil {
		if ctx.Err() != nil {
			return nil, 0, 0, ctx.Err()
		}
		var ee *exec.ExitError
		if errors.As(pErr, &ee) && ee.ExitCode() == 10 && remoteBin != "" {
			needDeploy = true
		} else {
			return nil, 0, 0, fmt.Errorf("prepare wsl scanner: %v (%s)", pErr, strings.TrimSpace(prepErr.String()))
		}
	}
	if remoteBin == "" {
		return nil, 0, 0, errors.New("empty wsl scanner path")
	}

	if needDeploy {
		deployScript := `
set -eu
bin="$1"
dir=$(dirname -- "$bin")
mkdir -p "$dir"
[ -d "$dir" ] && [ ! -L "$dir" ] && [ -O "$dir" ] || exit 3
chmod 700 "$dir"
tmp=$(mktemp "$dir/.diskscan.XXXXXX")
trap 'rm -f -- "$tmp"' EXIT
cat > "$tmp"
chmod 700 "$tmp"
mv -f -- "$tmp" "$bin"
trap - EXIT
`
		depCmd := exec.CommandContext(ctx, "wsl.exe", "-d", target.Distro, "-e", "sh", "-c", deployScript, "_", remoteBin)
		hideWinConsole(depCmd)
		depCmd.Stdin = bytes.NewReader(elfBytes)
		var depErr bytes.Buffer
		depCmd.Stderr = &depErr
		if derr := depCmd.Run(); derr != nil {
			return nil, 0, 0, fmt.Errorf("deploy wsl scanner: %v (%s)", derr, strings.TrimSpace(depErr.String()))
		}
	}

	// 2. 启动前再次在同进程中核验非符号链接与属主，然后 exec 扫描器流式解码紧凑二进制节点树
	execScript := `
set -eu
bin="$1"
shift
[ -f "$bin" ] && [ ! -L "$bin" ] && [ -O "$bin" ] && [ -x "$bin" ] || exit 4
exec "$bin" "$@"
`
	args := []string{"-d", target.Distro, "-e", "sh", "-c", execScript, "_", remoteBin, "-root", target.Path}
	if opts.ExcludeWSLMnt {
		args = append(args, "-exclude-mnt=true")
	} else {
		args = append(args, "-exclude-mnt=false")
	}
	if opts.Workers > 0 {
		args = append(args, "-workers", strconv.Itoa(opts.Workers))
	}

	start := time.Now()
	cmd := exec.CommandContext(ctx, "wsl.exe", args...)
	hideWinConsole(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, 0, 0, err
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		return nil, 0, 0, fmt.Errorf("start wsl scanner: %w", err)
	}

	tree, volTotal, volFree, readErr := ReadWireStream(stdout, target, EngineWSLHelper, opts.OnProgress)
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return nil, 0, 0, ctx.Err()
	}
	if readErr != nil {
		return nil, 0, 0, fmt.Errorf("decode wsl stream: %w (stderr: %s)", readErr, strings.TrimSpace(stderrBuf.String()))
	}
	if waitErr != nil && len(tree.Nodes) <= 1 {
		return nil, 0, 0, fmt.Errorf("wsl scanner exited: %w (%s)", waitErr, strings.TrimSpace(stderrBuf.String()))
	}

	if tree.ElapsedMs <= 0 {
		tree.ElapsedMs = time.Since(start).Milliseconds()
	}
	tree.Finalize()
	return tree, volTotal, volFree, nil
}

// scanWSLFallbackPOSIX 当目标 WSL 为 ARM64 或受限环境时，使用单次 POSIX du 扫描（严格保留 -x 与挂载排除，绝不退化到遍历 /mnt）
func scanWSLFallbackPOSIX(ctx context.Context, target ScanTarget, opts ScanOptions) (*ScanTree, error) {
	start := time.Now()
	args := []string{"-d", target.Distro, "-e", "du", "-x", "-k", "-d", "5",
		"--exclude=/proc", "--exclude=/sys", "--exclude=/dev", "--exclude=/run"}
	if opts.ExcludeWSLMnt {
		args = append(args, "--exclude=/mnt")
	}
	args = append(args, "--", target.Path)

	cmd := exec.CommandContext(ctx, "wsl.exe", args...)
	hideWinConsole(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()

	// 仅当 BusyBox du 不认识 --exclude 导致完全无输出时，降级为保留 -x 的 du -x -k -d 4（依然严格按同文件系统不跨 /mnt 9P 挂载！）
	if err != nil && stdout.Len() == 0 {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		fbCmd := exec.CommandContext(ctx, "wsl.exe", "-d", target.Distro, "-e", "du", "-x", "-k", "-d", "4", "--", target.Path)
		hideWinConsole(fbCmd)
		stdout.Reset()
		fbCmd.Stdout = &stdout
		err = fbCmd.Run()
		if err != nil && stdout.Len() == 0 {
			return nil, err
		}
	}

	tree := NewScanTree(target, EngineWSLFallback, 4096)
	dirByPath := map[string]uint32{target.Path: 0}
	ensureDirPath := func(p string) uint32 {
		p = path.Clean(p)
		if idx, ok := dirByPath[p]; ok {
			return idx
		}
		rel := strings.TrimPrefix(p, target.Path)
		rel = strings.TrimPrefix(rel, "/")
		if rel == "" {
			return 0
		}
		cur := uint32(0)
		curPath := target.Path
		for _, seg := range strings.Split(rel, "/") {
			if seg == "" {
				continue
			}
			if curPath == "/" {
				curPath = "/" + seg
			} else {
				curPath = curPath + "/" + seg
			}
			if existing, ok := dirByPath[curPath]; ok {
				cur = existing
				continue
			}
			idx := tree.AddChild(cur, seg, FlagDir, 0, 0, 0)
			dirByPath[curPath] = idx
			cur = idx
		}
		return cur
	}

	isExcludedFallbackPath := func(p string) bool {
		if p == "/proc" || strings.HasPrefix(p, "/proc/") ||
			p == "/sys" || strings.HasPrefix(p, "/sys/") ||
			p == "/dev" || strings.HasPrefix(p, "/dev/") ||
			p == "/run" || strings.HasPrefix(p, "/run/") {
			return true
		}
		if opts.ExcludeWSLMnt && (p == "/mnt" || strings.HasPrefix(p, "/mnt/")) {
			return true
		}
		return false
	}

	rawKB := make(map[string]int64)
	sc := bufio.NewScanner(bytes.NewReader(stdout.Bytes()))
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := sc.Text()
		tab := strings.IndexByte(line, '\t')
		if tab <= 0 {
			continue
		}
		kb, perr := strconv.ParseInt(strings.TrimSpace(line[:tab]), 10, 64)
		if perr != nil || kb < 0 {
			continue
		}
		p := path.Clean(line[tab+1:])
		if isExcludedFallbackPath(p) {
			continue
		}
		rawKB[p] = kb
		ensureDirPath(p)
	}

	for p, kb := range rawKB {
		idx := dirByPath[p]
		var childSum int64
		for ch := tree.Nodes[idx].FirstChild; ch != 0; ch = tree.Nodes[ch].NextSibling {
			cp := tree.FullPath(ch)
			childSum += rawKB[cp]
		}
		ownBytes := (kb - childSum) * 1024
		if ownBytes > 0 {
			tree.AddChild(idx, "<files>", 0, 0, ownBytes, ownBytes)
		}
	}

	tree.ElapsedMs = time.Since(start).Milliseconds()
	tree.Finalize()
	return tree, nil
}

// queryWSLRootCapacity 通过 df -B1 / 获取 WSL ext4 根分区的精确总容量与剩余可用字节数
func queryWSLRootCapacity(distro string) (total, used, available int64, ok bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "wsl.exe", "-d", distro, "-e", "df", "-P", "-B1", "/")
	hideWinConsole(cmd)
	out, err := cmd.Output()
	if err != nil {
		return 0, 0, 0, false
	}
	return parseWSLCapacity(out)
}

func parseWSLCapacity(out []byte) (total, used, available int64, ok bool) {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) < 2 {
		return 0, 0, 0, false
	}
	fields := strings.Fields(lines[len(lines)-1])
	if len(fields) < 4 {
		return 0, 0, 0, false
	}
	total, e1 := strconv.ParseInt(fields[1], 10, 64)
	used, e2 := strconv.ParseInt(fields[2], 10, 64)
	available, e3 := strconv.ParseInt(fields[3], 10, 64)
	if e1 != nil || e2 != nil || e3 != nil || total <= 0 || used < 0 || used > total || available < 0 || available > total {
		return 0, 0, 0, false
	}
	return total, used, available, true
}

// VHDXCompactPlan 描述 WSL2 虚拟磁盘安全压缩引导命令
type VHDXCompactPlan struct {
	Distro         string
	VHDXPath       string
	OptimizeVHDCmd string
	DiskpartScript string
	FullPowerShell string
}

// BuildVHDXCompactPlan 生成透明可审阅的 WSL2 ext4.vhdx 压缩命令（不自动静默强停用户正在运行的 WSL）
func BuildVHDXCompactPlan(v *VHDXSummary) VHDXCompactPlan {
	if v == nil || strings.TrimSpace(v.VHDXPath) == "" {
		return VHDXCompactPlan{}
	}
	p := v.VHDXPath
	escapedPS := strings.ReplaceAll(p, "'", "''")
	optCmd := fmt.Sprintf("wsl --shutdown; Optimize-VHD -Path '%s' -Mode Full", escapedPS)
	dpScript := fmt.Sprintf("select vdisk file=\"%s\"\nattach vdisk readonly\ncompact vdisk\ndetach vdisk\nexit", p)
	fullPS := fmt.Sprintf(
		"wsl --shutdown; if (Get-Command Optimize-VHD -ErrorAction SilentlyContinue) { Optimize-VHD -Path '%s' -Mode Full } else { $s = @'\nselect vdisk file=\"%s\"\nattach vdisk readonly\ncompact vdisk\ndetach vdisk\n'@; $s | diskpart }",
		escapedPS, p,
	)
	return VHDXCompactPlan{
		Distro:         v.Distro,
		VHDXPath:       p,
		OptimizeVHDCmd: optCmd,
		DiskpartScript: dpScript,
		FullPowerShell: fullPS,
	}
}

func hideWinConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000, // CREATE_NO_WINDOW
	}
}
