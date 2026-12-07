//go:build windows

package sysnet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/kit/i18n"
	"golang.org/x/sys/windows"
)

const (
	sysNetSeeMaskNoCloseProc  = 0x00000040
	sysNetSwHide              = 0
	sysNetErrCancelledWindows = 1223
)

var (
	shell32SysNetDLL          = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteExWSys    = shell32SysNetDLL.NewProc("ShellExecuteExW")
	dnsapiSysNetDLL           = windows.NewLazySystemDLL("dnsapi.dll")
	procDnsFlushResolverCache = dnsapiSysNetDLL.NewProc("DnsFlushResolverCache")
)

type sysNetShellExecuteInfoW struct {
	cbSize       uint32
	fMask        uint32
	hwnd         uintptr
	lpVerb       *uint16
	lpFile       *uint16
	lpParameters *uint16
	lpDirectory  *uint16
	nShow        int32
	hInstApp     uintptr
	lpIDList     uintptr
	lpClass      *uint16
	hkeyClass    uintptr
	dwHotKey     uint32
	hIcon        uintptr
	hProcess     windows.Handle
}

// SystemHostsPath 返回 Windows 系统 Hosts 文件路径
func SystemHostsPath() string {
	root := firstNonEmptyStr(os.Getenv("SystemRoot"), `C:\Windows`)
	return filepath.Join(root, "System32", "drivers", "etc", "hosts")
}

// IsWindowsAdmin 判断当前进程是否具备管理员权限
func IsWindowsAdmin() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// FlushDNS 执行 Windows DNS 客户端缓存刷新（优先直调 dnsapi.dll!DnsFlushResolverCache 零子进程，失败时回退 ipconfig /flushdns）
func FlushDNS(parent context.Context) error {
	if parent != nil && parent.Err() != nil {
		return parent.Err()
	}
	if err := procDnsFlushResolverCache.Find(); err == nil {
		if r, _, _ := procDnsFlushResolverCache.Call(); r != 0 {
			return nil
		}
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "ipconfig", "/flushdns")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return i18n.NewError("t_sysnet_err_flushdns_failed", "Failed to flush Windows DNS cache", nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(out.String())))
	}
	return nil
}

func isAccessDeniedWin(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrPermission) || errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return true
	}
	var errno syscall.Errno
	if errors.As(err, &errno) && errno == 5 {
		return true
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "access is denied") || strings.Contains(lower, "permission denied")
}

func writeHostsFileOS(ctx context.Context, hostsPath string, content []byte, flushDNS bool) (usedElevated bool, dnsFlushed bool, err error) {
	if err := os.MkdirAll(filepath.Dir(hostsPath), 0o755); err != nil && !isAccessDeniedWin(err) {
		return false, false, err
	}
	if werr := os.WriteFile(hostsPath, content, 0o644); werr == nil {
		if flushDNS {
			dnsFlushed = FlushDNS(ctx) == nil
		}
		return false, dnsFlushed, nil
	} else if !isAccessDeniedWin(werr) || IsWindowsAdmin() {
		return false, false, i18n.NewError("t_sysnet_err_hosts_write_failed", "Failed to write hosts file", nil, werr)
	}

	// 非管理员态写入系统 Hosts：通过单次 UAC 提权写入并顺带执行 ipconfig /flushdns
	flushed, uerr := writeHostsElevatedWin(hostsPath, content, flushDNS)
	if uerr != nil {
		return true, false, uerr
	}
	return true, flushed, nil
}

func writeHostsElevatedWin(hostsPath string, content []byte, flushDNS bool) (bool, error) {
	tmpDir, err := appcfg.MkdirTemp("agent_deck_hosts_uac_*")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(tmpDir)

	payloadPath := filepath.Join(tmpDir, "hosts_payload.txt")
	resultPath := filepath.Join(tmpDir, "result.json")
	scriptPath := filepath.Join(tmpDir, "apply_hosts.ps1")

	if err := os.WriteFile(payloadPath, content, 0o600); err != nil {
		return false, err
	}

	flushFlag := "$false"
	if flushDNS {
		flushFlag = "$true"
	}
	esc := func(s string) string { return strings.ReplaceAll(s, `'`, `''`) }

	psScript := fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$srcFile = '%s'
$dstFile = '%s'
$resultFile = '%s'
$doFlush = %s
$flushed = $false
try {
  $bytes = [System.IO.File]::ReadAllBytes($srcFile)
  if (Test-Path -LiteralPath $dstFile) {
    $attr = [System.IO.File]::GetAttributes($dstFile)
    if (($attr -band [System.IO.FileAttributes]::ReadOnly) -ne 0) {
      [System.IO.File]::SetAttributes($dstFile, ($attr -band (-bnot [System.IO.FileAttributes]::ReadOnly)))
    }
  }
  [System.IO.File]::WriteAllBytes($dstFile, $bytes)
  if ($doFlush) {
    try {
      $null = & ipconfig.exe /flushdns 2>&1
      $flushed = ($LASTEXITCODE -eq 0)
    } catch {
      $flushed = $false
    }
  }
  @{ ok = $true; flushed = $flushed; error = '' } | ConvertTo-Json -Compress | Set-Content -LiteralPath $resultFile -Encoding UTF8
} catch {
  @{ ok = $false; flushed = $false; error = $_.Exception.Message } | ConvertTo-Json -Compress | Set-Content -LiteralPath $resultFile -Encoding UTF8
  exit 1
}
`, esc(payloadPath), esc(hostsPath), esc(resultPath), flushFlag)

	bomScript := append([]byte{0xEF, 0xBB, 0xBF}, []byte(psScript)...)
	if err := os.WriteFile(scriptPath, bomScript, 0o600); err != nil {
		return false, err
	}

	if err := appcfg.RecordTemporaryFiles(payloadPath, scriptPath); err != nil {
		return false, err
	}

	params := fmt.Sprintf(`-NoProfile -NonInteractive -ExecutionPolicy Bypass -File "%s"`, scriptPath)
	if err := runElevatedHiddenSysNet("powershell.exe", params, 45*time.Second); err != nil {
		return false, err
	}

	resBytes, err := os.ReadFile(resultPath)
	if err != nil {
		return false, i18n.NewError("t_sysnet_err_hosts_uac_no_result", "Elevated hosts update did not return a result", nil, err)
	}
	resBytes = []byte(strings.TrimPrefix(string(resBytes), "\xef\xbb\xbf"))
	var res struct {
		OK      bool   `json:"ok"`
		Flushed bool   `json:"flushed"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal(resBytes, &res); err != nil {
		return false, err
	}
	if !res.OK {
		return false, i18n.NewError("t_sysnet_err_hosts_write_failed", "Failed to write hosts file", nil, errors.New(res.Error))
	}
	return res.Flushed, nil
}

func runElevatedHiddenSysNet(exe, params string, timeout time.Duration) error {
	verbPtr, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	filePtr, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	paramsPtr, err := windows.UTF16PtrFromString(params)
	if err != nil {
		return err
	}

	sei := sysNetShellExecuteInfoW{
		fMask:        sysNetSeeMaskNoCloseProc,
		lpVerb:       verbPtr,
		lpFile:       filePtr,
		lpParameters: paramsPtr,
		nShow:        sysNetSwHide,
	}
	sei.cbSize = uint32(unsafe.Sizeof(sei))

	r, _, callErr := procShellExecuteExWSys.Call(uintptr(unsafe.Pointer(&sei)))
	if r == 0 {
		if errno, ok := callErr.(syscall.Errno); ok && errno == sysNetErrCancelledWindows {
			return i18n.NewError("t_sysnet_err_hosts_uac_cancelled", "Administrator UAC prompt was cancelled; hosts file was not modified", nil, nil)
		}
		return i18n.NewError("t_sysnet_err_hosts_uac_failed", "Failed to request administrator UAC elevation", nil, callErr)
	}
	if sei.hProcess != 0 {
		defer windows.CloseHandle(sei.hProcess)
		ms := uint32(timeout.Milliseconds())
		if ms == 0 {
			ms = 45000
		}
		ev, werr := windows.WaitForSingleObject(sei.hProcess, ms)
		if werr != nil {
			return werr
		}
		if ev == uint32(windows.WAIT_TIMEOUT) {
			_ = windows.TerminateProcess(sei.hProcess, 1)
			return i18n.NewError("t_sysnet_err_hosts_uac_timeout", "Elevated hosts update timed out", nil, nil)
		}
	}
	return nil
}
