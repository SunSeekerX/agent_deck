//go:build windows

package windrv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"agent_deck/internal/kit/winelev"
	"golang.org/x/sys/windows"
)

const (
	OpDeletePackages    = "windrv.delete_packages"
	OpAddInstallInf     = "windrv.add_install_inf"
	OpRemoveGhostDevice = "windrv.remove_ghost_device"
	OpRestoreBackup     = "windrv.restore_backup"
	OpRollbackDevice      = "windrv.rollback_device"
	OpToggleDevice        = "windrv.toggle_device"
	OpReenumerateHardware = "windrv.reenumerate_hardware"

	exitCodeSuccess             = 0
	exitCodeNoMoreItems         = 259
	exitCodeSuccessRebootInit   = 1641
	exitCodeSuccessRebootReq    = 3010
)

type deletePackagesPayload struct {
	PublishedNames []string `json:"publishedNames"`
	Uninstall      bool     `json:"uninstall"`
	CreateRestore  bool     `json:"createRestore"`
	RestoreDesc    string   `json:"restoreDesc,omitempty"`
}

type addInstallInfPayload struct {
	InfPaths      []string `json:"infPaths"`
	Install       bool     `json:"install"`
	CreateRestore bool     `json:"createRestore"`
	RestoreDesc   string   `json:"restoreDesc,omitempty"`
}

type ghostDevicePayload struct {
	InstanceID string `json:"instanceId"`
}

type rollbackDevicePayload struct {
	InstanceID    string `json:"instanceId"`
	CreateRestore bool   `json:"createRestore"`
	RestoreDesc   string `json:"restoreDesc,omitempty"`
}

type toggleDevicePayload struct {
	InstanceID string `json:"instanceId"`
	Enable     bool   `json:"enable"`
}

func init() {
	winelev.RegisterHandler(OpDeletePackages, handleDeletePackagesElevated)
	winelev.RegisterHandler(OpAddInstallInf, handleAddInstallInfElevated)
	winelev.RegisterHandler(OpRemoveGhostDevice, handleRemoveGhostElevated)
	winelev.RegisterHandler(OpRollbackDevice, handleRollbackElevated)
	winelev.RegisterHandler(OpToggleDevice, handleToggleDeviceElevated)
	winelev.RegisterHandler(OpReenumerateHardware, handleReenumerateHardwareElevated)
}

func systemExe(name string) string {
	sysDir, err := windows.GetSystemDirectory()
	if err != nil || strings.TrimSpace(sysDir) == "" {
		sysDir = `C:\Windows\System32`
	}
	return filepath.Join(sysDir, name)
}

// runPnPUtil 严格从 System32 执行 pnputil.exe 并仅通过退出码判成败（绝不解析本地化文本）。
func runPnPUtil(ctx context.Context, args ...string) (exitCode int, reboot bool, err error) {
	cmd := exec.CommandContext(ctx, systemExe("pnputil.exe"), args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, runErr := cmd.CombinedOutput()
	if runErr == nil {
		return exitCodeSuccess, false, nil
	}
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		code := exitErr.ExitCode()
		switch code {
		case exitCodeSuccess:
			return code, false, nil
		case exitCodeSuccessRebootReq, exitCodeSuccessRebootInit:
			return code, true, nil
		case exitCodeNoMoreItems:
			return code, false, nil
		default:
			msg := strings.TrimSpace(string(out))
			if len(msg) > 240 {
				msg = msg[:240]
			}
			return code, false, fmt.Errorf("pnputil exit %d: %s", code, msg)
		}
	}
	return -1, false, runErr
}

func expandCabArchive(ctx context.Context, cabPath, extractDir string) error {
	cmd := exec.CommandContext(ctx, systemExe("expand.exe"), cabPath, "-F:*", extractDir)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("expand.exe failed: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func handleDeletePackagesElevated(ctx context.Context, raw json.RawMessage) (json.RawMessage, bool, error) {
	var p deletePackagesPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, false, err
	}
	if p.CreateRestore {
		if rerr := winelev.CreateSystemRestorePointLocal(p.RestoreDesc); rerr != nil {
			return nil, false, fmt.Errorf("create system restore point before deleting drivers failed: %w", rerr)
		}
	}
	results := make([]DeleteResult, 0, len(p.PublishedNames))
	anyReboot := false
	okCount := 0
	firstErr := ""
	for _, pub := range p.PublishedNames {
		if ctx.Err() != nil {
			res := DeleteResult{PublishedName: pub, OK: false, Error: ctx.Err().Error()}
			if firstErr == "" {
				firstErr = res.Error
			}
			results = append(results, res)
			continue
		}
		if !IsValidOEMInfName(pub) {
			res := DeleteResult{PublishedName: pub, OK: false, Error: "invalid oem inf name"}
			if firstErr == "" {
				firstErr = res.Error
			}
			results = append(results, res)
			continue
		}
		args := []string{"/delete-driver", pub}
		if p.Uninstall {
			args = append(args, "/uninstall")
		}
		code, reboot, err := runPnPUtil(ctx, args...)
		if reboot {
			anyReboot = true
		}
		res := DeleteResult{
			PublishedName:  pub,
			OK:             err == nil,
			RebootRequired: reboot,
			ExitCode:       code,
		}
		if err != nil {
			res.Error = err.Error()
			if firstErr == "" {
				firstErr = res.Error
			}
		} else {
			okCount++
		}
		results = append(results, res)
	}
	out, _ := json.Marshal(results)
	if len(results) > 0 && okCount == 0 {
		return out, anyReboot, fmt.Errorf("all %d driver deletion(s) failed: %s", len(results), firstErr)
	}
	return out, anyReboot, nil
}

func handleAddInstallInfElevated(ctx context.Context, raw json.RawMessage) (json.RawMessage, bool, error) {
	var p addInstallInfPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, false, err
	}
	if p.CreateRestore {
		if rerr := winelev.CreateSystemRestorePointLocal(p.RestoreDesc); rerr != nil {
			return nil, false, fmt.Errorf("create system restore point before installing drivers failed: %w", rerr)
		}
	}
	results := make([]DeleteResult, 0, len(p.InfPaths))
	anyReboot := false
	okCount := 0
	firstErr := ""
	for _, inf := range p.InfPaths {
		if ctx.Err() != nil {
			res := DeleteResult{OriginalName: filepath.Base(inf), OK: false, Error: ctx.Err().Error()}
			if firstErr == "" {
				firstErr = res.Error
			}
			results = append(results, res)
			continue
		}
		clean := filepath.Clean(strings.TrimSpace(inf))
		if !filepath.IsAbs(clean) || !strings.EqualFold(filepath.Ext(clean), ".inf") {
			res := DeleteResult{OriginalName: inf, OK: false, Error: "invalid absolute .inf path"}
			if firstErr == "" {
				firstErr = res.Error
			}
			results = append(results, res)
			continue
		}
		args := []string{"/add-driver", clean}
		if p.Install {
			args = append(args, "/install")
		}
		code, reboot, err := runPnPUtil(ctx, args...)
		if reboot {
			anyReboot = true
		}
		res := DeleteResult{
			OriginalName:   filepath.Base(clean),
			OK:             err == nil,
			RebootRequired: reboot,
			ExitCode:       code,
		}
		if err != nil {
			res.Error = err.Error()
			if firstErr == "" {
				firstErr = res.Error
			}
		} else {
			okCount++
		}
		results = append(results, res)
	}
	out, _ := json.Marshal(results)
	if len(results) > 0 && okCount == 0 {
		return out, anyReboot, fmt.Errorf("all %d driver installation(s) failed: %s", len(results), firstErr)
	}
	return out, anyReboot, nil
}

func handleRemoveGhostElevated(ctx context.Context, raw json.RawMessage) (json.RawMessage, bool, error) {
	var p ghostDevicePayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, false, err
	}
	id := strings.TrimSpace(p.InstanceID)
	if id == "" {
		return nil, false, errors.New("empty device instance ID")
	}
	// 删除幽灵设备前二次复检确认该设备当前确实未连接（绝不误删在线设备）
	u16, err := windows.UTF16PtrFromString(id)
	if err != nil {
		return nil, false, err
	}
	var devInst uint32
	if cr, _, _ := procCMLocateDevNodeW.Call(uintptr(unsafe.Pointer(&devInst)), uintptr(unsafe.Pointer(u16)), cmLocateDevNodePhantom); cr == crSuccess {
		var st, prob uint32
		if stCR, _, _ := procCMGetDevNodeStatus.Call(uintptr(unsafe.Pointer(&st)), uintptr(unsafe.Pointer(&prob)), uintptr(devInst), 0); stCR == crSuccess {
			return nil, false, errors.New("refused: device is currently connected")
		}
	}
	_, reboot, err := runPnPUtil(ctx, "/remove-device", id)
	return nil, reboot, err
}

func handleRollbackElevated(_ context.Context, raw json.RawMessage) (json.RawMessage, bool, error) {
	var p rollbackDevicePayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, false, err
	}
	if p.CreateRestore {
		if rerr := winelev.CreateSystemRestorePointLocal(p.RestoreDesc); rerr != nil {
			return nil, false, fmt.Errorf("create system restore point before driver rollback failed: %w", rerr)
		}
	}
	reboot, err := rollbackDeviceDriverLocal(p.InstanceID)
	return nil, reboot, err
}

func handleReenumerateHardwareElevated(_ context.Context, _ json.RawMessage) (json.RawMessage, bool, error) {
	if err := ReenumerateHardware(); err != nil {
		return nil, false, err
	}
	return nil, false, nil
}

func handleToggleDeviceElevated(ctx context.Context, raw json.RawMessage) (json.RawMessage, bool, error) {
	var p toggleDevicePayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, false, err
	}
	id := strings.TrimSpace(p.InstanceID)
	if id == "" {
		return nil, false, errors.New("empty device instance ID")
	}
	verb := "/disable-device"
	if p.Enable {
		verb = "/enable-device"
	}
	_, reboot, err := runPnPUtil(ctx, verb, id)
	return nil, reboot, err
}

// DeletePackagesElevated 通过单次 UAC 提权管道批量删除经核验的 DriverStore 驱动包。
func DeletePackagesElevated(ctx context.Context, publishedNames []string, uninstall, createRestore bool, restoreDesc string) ([]DeleteResult, bool, error) {
	raw, err := json.Marshal(deletePackagesPayload{
		PublishedNames: publishedNames,
		Uninstall:      uninstall,
		CreateRestore:  createRestore,
		RestoreDesc:    restoreDesc,
	})
	if err != nil {
		return nil, false, err
	}
	resp, err := winelev.Execute(ctx, winelev.Request{
		Op:        OpDeletePackages,
		Payload:   raw,
		TimeoutMS: 240_000,
	})
	var results []DeleteResult
	if len(resp.Payload) > 0 {
		_ = json.Unmarshal(resp.Payload, &results)
	}
	return results, resp.RebootRequired, err
}

// AddInstallInfsElevated 通过单次 UAC 提权管道批量安装本地 .inf 驱动包（本地安装或离线备份恢复）。
func AddInstallInfsElevated(ctx context.Context, infPaths []string, install, createRestore bool, restoreDesc string) ([]DeleteResult, bool, error) {
	raw, err := json.Marshal(addInstallInfPayload{
		InfPaths:      infPaths,
		Install:       install,
		CreateRestore: createRestore,
		RestoreDesc:   restoreDesc,
	})
	if err != nil {
		return nil, false, err
	}
	resp, err := winelev.Execute(ctx, winelev.Request{
		Op:        OpAddInstallInf,
		Payload:   raw,
		TimeoutMS: 300_000,
	})
	var results []DeleteResult
	if len(resp.Payload) > 0 {
		_ = json.Unmarshal(resp.Payload, &results)
	}
	return results, resp.RebootRequired, err
}

// RemoveGhostDeviceElevated 安全移除单个已断开连接的幽灵设备节点。
func RemoveGhostDeviceElevated(ctx context.Context, instanceID string) (bool, error) {
	raw, err := json.Marshal(ghostDevicePayload{InstanceID: instanceID})
	if err != nil {
		return false, err
	}
	resp, err := winelev.Execute(ctx, winelev.Request{
		Op:        OpRemoveGhostDevice,
		Payload:   raw,
		TimeoutMS: 60_000,
	})
	return resp.RebootRequired, err
}

// RollbackDeviceElevated 调用 newdev.dll!DiRollbackDriver 将指定设备回滚至上一版本驱动。
func RollbackDeviceElevated(ctx context.Context, instanceID string, createRestore bool, restoreDesc string) (bool, error) {
	raw, err := json.Marshal(rollbackDevicePayload{
		InstanceID:    instanceID,
		CreateRestore: createRestore,
		RestoreDesc:   restoreDesc,
	})
	if err != nil {
		return false, err
	}
	resp, err := winelev.Execute(ctx, winelev.Request{
		Op:        OpRollbackDevice,
		Payload:   raw,
		TimeoutMS: 120_000,
	})
	return resp.RebootRequired, err
}

// ToggleDeviceElevated 启用或禁用指定硬件设备。
func ToggleDeviceElevated(ctx context.Context, instanceID string, enable bool) (bool, error) {
	raw, err := json.Marshal(toggleDevicePayload{
		InstanceID: instanceID,
		Enable:     enable,
	})
	if err != nil {
		return false, err
	}
	resp, err := winelev.Execute(ctx, winelev.Request{
		Op:        OpToggleDevice,
		Payload:   raw,
		TimeoutMS: 60_000,
	})
	return resp.RebootRequired, err
}

// ReenumerateHardwareElevated 通过按需 UAC 提权（含 SeLoadDriverPrivilege 启用）重新扫描即插即用硬件改动。
func ReenumerateHardwareElevated(ctx context.Context) error {
	_, err := winelev.Execute(ctx, winelev.Request{
		Op:        OpReenumerateHardware,
		TimeoutMS: 60_000,
	})
	return err
}
