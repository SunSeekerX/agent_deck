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

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/kit/i18n"
	"golang.org/x/sys/windows"
)

func enrichAdaptersPlatform(list []LocalAdapterInfo) []LocalAdapterInfo {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "powershell.exe",
		"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-Command", "[Console]::OutputEncoding=[System.Text.UTF8Encoding]::new($false); Get-NetAdapter | Select-Object Name,InterfaceDescription,Status,MacAddress,ifIndex,AdminStatus | ConvertTo-Json -Compress",
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return list
	}
	recs, err := ParseWindowsNetAdapterJSON(stdout.Bytes())
	if err != nil || len(recs) == 0 {
		return list
	}
	return MergeWindowsNetAdapters(list, recs)
}

// SetLocalAdaptersEnabled 在 Windows 上通过 Enable-NetAdapter / Disable-NetAdapter 批量启用或禁用网卡；
// 当前非管理员时自动走单次 UAC 提权执行。
func SetLocalAdaptersEnabled(ctx context.Context, names []string, enable bool) (AdapterToggleResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	validNames, err := ValidateAdapterNames(names)
	if err != nil {
		return AdapterToggleResult{}, err
	}

	tmpDir, err := appcfg.MkdirTemp("agent_deck_nic_uac_*")
	if err != nil {
		return AdapterToggleResult{}, err
	}
	defer os.RemoveAll(tmpDir)

	resultPath := filepath.Join(tmpDir, "result.json")
	scriptPath := filepath.Join(tmpDir, "toggle_adapters.ps1")
	psScript := BuildAdapterTogglePSScript(validNames, enable, resultPath)
	bomScript := append([]byte{0xEF, 0xBB, 0xBF}, []byte(psScript)...)
	if err := os.WriteFile(scriptPath, bomScript, 0o600); err != nil {
		return AdapterToggleResult{}, err
	}
	_ = appcfg.RecordTemporaryFiles(scriptPath)

	elevated := windows.GetCurrentProcessToken().IsElevated()
	if elevated {
		runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(runCtx, "powershell.exe",
			"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
			"-File", scriptPath,
		)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		_ = cmd.Run()
	} else {
		params := fmt.Sprintf(`-NoProfile -NonInteractive -ExecutionPolicy Bypass -File "%s"`, scriptPath)
		if err := runElevatedHiddenSysNet("powershell.exe", params, 45*time.Second); err != nil {
			return AdapterToggleResult{}, err
		}
	}

	resBytes, rerr := os.ReadFile(resultPath)
	if rerr != nil {
		return AdapterToggleResult{}, i18n.NewError("t_sysnet_err_adapter_toggle_no_result", "Elevated adapter operation did not return a result", nil, rerr)
	}
	resBytes = []byte(strings.TrimPrefix(string(resBytes), "\xef\xbb\xbf"))
	var parsed struct {
		OK        bool            `json:"ok"`
		Succeeded json.RawMessage `json:"succeeded"`
		Failed    json.RawMessage `json:"failed"`
		Error     string          `json:"error"`
	}
	if uerr := json.Unmarshal(resBytes, &parsed); uerr != nil {
		return AdapterToggleResult{}, uerr
	}
	out := AdapterToggleResult{
		Succeeded: parsePSStringSlice(parsed.Succeeded),
		Failed:    parsePSStringSlice(parsed.Failed),
		Error:     parsed.Error,
	}
	if !parsed.OK {
		return out, i18n.NewError("t_sysnet_err_adapter_toggle_failed", "Failed to update network adapter state", nil, errors.New(parsed.Error))
	}
	return out, nil
}

func parsePSStringSlice(raw json.RawMessage) []string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return nil
	}
	if strings.HasPrefix(s, "[") {
		var arr []string
		if err := json.Unmarshal([]byte(s), &arr); err == nil {
			return arr
		}
		return nil
	}
	var single string
	if err := json.Unmarshal([]byte(s), &single); err == nil && single != "" {
		return []string{single}
	}
	return nil
}
