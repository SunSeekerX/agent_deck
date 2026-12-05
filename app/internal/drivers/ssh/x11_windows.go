//go:build windows

package sshcore

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"time"
)

var x11LookPathWSLFn = exec.LookPath

func runHiddenWSLCommand(ctx context.Context, wslExe string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, wslExe, args...)
	configureHiddenProc(cmd)
	cmd.Stdin = nil
	cmd.Env = append(os.Environ(), "WSL_UTF8=1")
	return cmd.Output()
}

// detectWindowsWSLgX11 在 Windows 上以隐藏窗口和有界超时探测运行中或默认 WSL 发行版的 WSLg X11 Socket
func detectWindowsWSLgX11() (network, addr string, ok bool) {
	wslExe, err := x11LookPathWSLFn("wsl.exe")
	if err != nil || wslExe == "" {
		return "", "", false
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	// 优先探测已运行中的 WSL 发行版，避免冷启动未运行的发行版
	if rawList, lerr := runHiddenWSLCommand(ctx, wslExe, "-l", "-q", "--running"); lerr == nil {
		for _, distro := range decodeWSLListOutput(rawList) {
			pctx, pcancel := context.WithTimeout(ctx, 1200*time.Millisecond)
			_, perr := runHiddenWSLCommand(pctx, wslExe, buildWSLgProbeArgs(distro, x11DefaultWSLgSocket)...)
			pcancel()
			if perr == nil {
				return "wslg", distro + ":" + x11DefaultWSLgSocket, true
			}
		}
	}

	pctx, pcancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	_, perr := runHiddenWSLCommand(pctx, wslExe, buildWSLgProbeArgs("", x11DefaultWSLgSocket)...)
	pcancel()
	if perr == nil {
		return "wslg", ":" + x11DefaultWSLgSocket, true
	}
	return "", "", false
}

// dialWindowsWSLgX11 启动隐藏的 wsl.exe 标准流桥接进程，将远程 X11 通道接入 WSLg Unix Socket
func dialWindowsWSLgX11(addr string, _ time.Duration) (net.Conn, error) {
	distro, sockPath, ok := parseWSLgX11Addr(addr)
	if !ok {
		return nil, errors.New("invalid WSLg X11 endpoint address")
	}
	wslExe, err := x11LookPathWSLFn("wsl.exe")
	if err != nil || wslExe == "" {
		return nil, errors.New("wsl.exe is not available for WSLg X11 bridge")
	}

	cmd := exec.Command(wslExe, buildWSLgBridgeArgs(distro, sockPath)...)
	configureHiddenProc(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, err
	}
	return &cmdPipeConn{cmd: cmd, r: stdout, w: stdin}, nil
}
