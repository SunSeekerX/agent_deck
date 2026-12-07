//go:build windows

package winclean

import (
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

	"agent_deck/internal/kit/winelev"
	"agent_deck/internal/kit/winfs"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const (
	OpCleanWUDownload      = "winclean.clean_wu_download"
	OpPurgeVolumeCache     = "winclean.purge_volume_cache"
	OpDeleteElevatedTrees  = "winclean.delete_elevated_trees"
	OpDISMComponentCleanup = "winclean.dism_component_cleanup"
	OpScanMSIOrphans       = "winclean.scan_msi_orphans"
	OpQuarantineMSI        = "winclean.quarantine_msi"
	OpRestoreMSIQuarantine = "winclean.restore_msi_quarantine"
)

type purgeVCPayload struct {
	HandlerName string `json:"handlerName"`
	DriveRoot   string `json:"driveRoot"`
}

type elevatedTreeSpec struct {
	AllowedRoot  string   `json:"allowedRoot"`
	TargetPath   string   `json:"targetPath"`
	Patterns     []string `json:"patterns,omitempty"`
	Recurse      bool     `json:"recurse"`
	OlderHours   int      `json:"olderHours"`
	KeepRoot     bool     `json:"keepRoot"`
	DeleteMode   string   `json:"deleteMode,omitempty"`
	ExcludePaths []string `json:"excludePaths,omitempty"`
}

type deleteElevatedTreesPayload struct {
	Specs []elevatedTreeSpec `json:"specs"`
}

type cleanWUPayload struct {
	DeleteMode   string   `json:"deleteMode,omitempty"`
	ExcludePaths []string `json:"excludePaths,omitempty"`
}

type dismPayload struct {
	ResetBase bool `json:"resetBase"`
}

type quarantineMSIPayload struct {
	Paths         []string `json:"paths"`
	QuarantineDir string   `json:"quarantineDir"`
}

type restoreMSIPayload struct {
	QuarantineDir string            `json:"quarantineDir"`
	Item          MSIQuarantineItem `json:"item"`
}

func init() {
	winelev.RegisterHandler(OpCleanWUDownload, handleCleanWUDownloadElevated)
	winelev.RegisterHandler(OpPurgeVolumeCache, handlePurgeVolumeCacheElevated)
	winelev.RegisterHandler(OpDeleteElevatedTrees, handleDeleteElevatedTreesElevated)
	winelev.RegisterHandler(OpDISMComponentCleanup, handleDISMCleanupElevated)
	winelev.RegisterHandler(OpScanMSIOrphans, handleScanMSIOrphansElevated)
	winelev.RegisterHandler(OpQuarantineMSI, handleQuarantineMSIElevated)
	winelev.RegisterHandler(OpRestoreMSIQuarantine, handleRestoreMSIElevated)
}

func handleCleanWUDownloadElevated(ctx context.Context, raw json.RawMessage) (json.RawMessage, bool, error) {
	var p cleanWUPayload
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &p)
	}
	stats, err := cleanWindowsUpdateDownloadLocal(ctx, p.DeleteMode, p.ExcludePaths)
	out, _ := json.Marshal(stats)
	return out, false, err
}

func handlePurgeVolumeCacheElevated(ctx context.Context, raw json.RawMessage) (json.RawMessage, bool, error) {
	var p purgeVCPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, false, err
	}
	freed, err := PurgeVolumeCacheLocal(ctx, p.HandlerName, p.DriveRoot)
	out, _ := json.Marshal(map[string]int64{"freedBytes": freed})
	return out, false, err
}

func handleDeleteElevatedTreesElevated(ctx context.Context, raw json.RawMessage) (json.RawMessage, bool, error) {
	var p deleteElevatedTreesPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, false, err
	}
	merged := ExecuteElevatedTreeSpecsLocal(ctx, p.Specs, isAllowedElevatedCleanRoot)
	out, _ := json.Marshal(merged)
	return out, false, nil
}

// ExecuteElevatedTreeSpecsLocal 按完整过滤条件（Patterns/Recurse/OlderHours/DeleteMode/ExcludePaths）
// 在允许的系统缓存根边界内执行目录清理（抽取为独立函数供提权处理器与隔离单测复用）。
func ExecuteElevatedTreeSpecsLocal(ctx context.Context, specs []elevatedTreeSpec, allowRoot func(string) bool) winfs.DeleteStats {
	var merged winfs.DeleteStats
	for _, s := range specs {
		if ctx.Err() != nil {
			break
		}
		if allowRoot != nil && !allowRoot(s.AllowedRoot) {
			merged.SkippedProtected++
			merged.Errors = append(merged.Errors, "elevated root rejected: "+s.AllowedRoot)
			continue
		}
		older := time.Duration(s.OlderHours) * time.Hour
		mode := strings.TrimSpace(s.DeleteMode)
		if mode == "" {
			mode = "permanent"
		}
		st := winfs.DeleteTreeFiltered(ctx, winfs.DeleteTreeOptions{
			AllowedRoot:  s.AllowedRoot,
			TargetPath:   s.TargetPath,
			Patterns:     s.Patterns,
			Recurse:      s.Recurse,
			OlderThan:    older,
			KeepRoot:     s.KeepRoot,
			DeleteMode:   mode,
			ExcludePaths: s.ExcludePaths,
			IsProtected:  IsProtectedCleanPath,
		})
		merged.DeletedFiles += st.DeletedFiles
		merged.DeletedDirs += st.DeletedDirs
		merged.FreedBytes += st.FreedBytes
		merged.RecycledBytes += st.RecycledBytes
		merged.SkippedLocked += st.SkippedLocked
		merged.SkippedRecent += st.SkippedRecent
		merged.SkippedProtected += st.SkippedProtected
		merged.SkippedReparse += st.SkippedReparse
		merged.LockedPaths = append(merged.LockedPaths, st.LockedPaths...)
		merged.Errors = append(merged.Errors, st.Errors...)
	}
	return merged
}

func handleDISMCleanupElevated(ctx context.Context, raw json.RawMessage) (json.RawMessage, bool, error) {
	var p dismPayload
	_ = json.Unmarshal(raw, &p)
	sysDir, err := windows.GetSystemDirectory()
	if err != nil || sysDir == "" {
		sysDir = `C:\Windows\System32`
	}
	args := []string{"/Online", "/Cleanup-Image", "/StartComponentCleanup"}
	if p.ResetBase {
		args = append(args, "/ResetBase")
	}
	cmd := exec.CommandContext(ctx, filepath.Join(sysDir, "Dism.exe"), args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, runErr := cmd.CombinedOutput()
	if runErr != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 260 {
			msg = msg[:260]
		}
		return nil, false, fmt.Errorf("DISM failed: %v (%s)", runErr, msg)
	}
	return nil, false, nil
}

// isAllowedElevatedCleanRoot 限定提权批量清理仅可作用于已核准的系统缓存根目录，严禁任意全盘路径传入。
func isAllowedElevatedCleanRoot(root string) bool {
	norm := normalizeLower(root)
	winDir := normalizeLower(os.Getenv("SystemRoot"))
	if winDir == "" {
		winDir = `c:\windows`
	}
	progData := normalizeLower(os.Getenv("ProgramData"))
	if progData == "" {
		progData = `c:\programdata`
	}
	allowed := []string{
		filepath.Join(winDir, "temp"),
		filepath.Join(winDir, "minidump"),
		filepath.Join(winDir, "livekernelreports"),
		filepath.Join(winDir, "logs", "cbs"),
		filepath.Join(winDir, "softwaredistribution", "download"),
		filepath.Join(progData, "microsoft", "windows", "wer"),
		filepath.Join(progData, "nvidia corporation", "nv_cache"),
		filepath.Join(progData, "nvidia corporation", "downloader"),
		filepath.Join(progData, "intel", "shadercache"),
		`c:\nvidia`,
		`c:\amd`,
	}
	for _, a := range allowed {
		if winfs.IsPathWithinRoot(a, norm) {
			return true
		}
	}
	return false
}

// cleanWindowsUpdateDownloadLocal 通过原生 SCM 严格停启 wuauserv/bits（停服失败或超时立即中止清理，
// 恢复服务失败明确上报），仅清理 %SystemRoot%\SoftwareDistribution\Download（不碰 DataStore 与 catroot2）。
func cleanWindowsUpdateDownloadLocal(ctx context.Context, deleteMode string, excludePaths []string) (stats winfs.DeleteStats, retErr error) {
	winDir := os.Getenv("SystemRoot")
	if winDir == "" {
		winDir = `C:\Windows`
	}
	dlDir := filepath.Join(winDir, "SoftwareDistribution", "Download")

	m, err := mgr.Connect()
	if err != nil {
		return winfs.DeleteStats{}, fmt.Errorf("connect Windows Service Control Manager before WU cleanup: %w", err)
	}
	defer m.Disconnect()

	var stopped []string
	defer func() {
		var restoreErrs []error
		for i := len(stopped) - 1; i >= 0; i-- {
			if serr := startServiceChecked(m, stopped[i]); serr != nil {
				restoreErrs = append(restoreErrs, fmt.Errorf("restart service %s: %w", stopped[i], serr))
			}
		}
		if len(restoreErrs) > 0 {
			retErr = errors.Join(retErr, errors.Join(restoreErrs...))
		}
	}()

	for _, svcName := range []string{"wuauserv", "bits"} {
		wasRunning, serr := stopServiceIfRunning(ctx, m, svcName, 25*time.Second)
		if wasRunning {
			stopped = append(stopped, svcName)
		}
		if serr != nil {
			return winfs.DeleteStats{}, fmt.Errorf("stop Windows Update service %s before cleanup: %w", svcName, serr)
		}
	}

	mode := strings.TrimSpace(deleteMode)
	if mode == "" {
		mode = "permanent"
	}
	stats = winfs.DeleteTreeFiltered(ctx, winfs.DeleteTreeOptions{
		AllowedRoot:  dlDir,
		TargetPath:   dlDir,
		Recurse:      true,
		KeepRoot:     true,
		DeleteMode:   mode,
		ExcludePaths: excludePaths,
		IsProtected:  IsProtectedCleanPath,
	})
	return stats, nil
}

func stopServiceIfRunning(ctx context.Context, m *mgr.Mgr, name string, timeout time.Duration) (wasRunning bool, err error) {
	s, err := m.OpenService(name)
	if err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return false, nil
		}
		return false, err
	}
	defer s.Close()

	st, err := s.Query()
	if err != nil {
		return false, err
	}
	if st.State == svc.Stopped {
		return false, nil
	}
	wasRunning = true
	if st.State != svc.StopPending {
		if _, err := s.Control(svc.Stop); err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
			return wasRunning, err
		}
	}
	deadline := time.Now().Add(timeout)
	for {
		if ctx != nil && ctx.Err() != nil {
			return wasRunning, ctx.Err()
		}
		cur, qerr := s.Query()
		if qerr != nil {
			return wasRunning, qerr
		}
		if cur.State == svc.Stopped {
			return wasRunning, nil
		}
		if time.Now().After(deadline) {
			return wasRunning, fmt.Errorf("timed out after %s waiting for service %s to stop (current state=%d)", timeout, name, cur.State)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func startServiceChecked(m *mgr.Mgr, name string) error {
	s, err := m.OpenService(name)
	if err != nil {
		return err
	}
	defer s.Close()
	if err := s.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return err
	}
	return nil
}

// CleanWindowsUpdateDownloadElevated 经单次 UAC 提权清理 Windows Update Download 缓存。
func CleanWindowsUpdateDownloadElevated(ctx context.Context, deleteMode string, excludePaths []string) (winfs.DeleteStats, error) {
	raw, _ := json.Marshal(cleanWUPayload{
		DeleteMode:   deleteMode,
		ExcludePaths: excludePaths,
	})
	resp, err := winelev.Execute(ctx, winelev.Request{
		Op:        OpCleanWUDownload,
		Payload:   raw,
		TimeoutMS: 120_000,
	})
	var stats winfs.DeleteStats
	if len(resp.Payload) > 0 {
		_ = json.Unmarshal(resp.Payload, &stats)
	}
	return stats, err
}

// PurgeVolumeCacheElevated 经单次 UAC 提权执行白名单官方 VolumeCaches COM 处理器。
func PurgeVolumeCacheElevated(ctx context.Context, handlerName, driveRoot string) (int64, error) {
	if !SafeVolumeCacheHandlers[handlerName] {
		return 0, errors.New("handler not allowed")
	}
	raw, _ := json.Marshal(purgeVCPayload{HandlerName: handlerName, DriveRoot: driveRoot})
	resp, err := winelev.Execute(ctx, winelev.Request{
		Op:        OpPurgeVolumeCache,
		Payload:   raw,
		TimeoutMS: 300_000,
	})
	var out struct {
		FreedBytes int64 `json:"freedBytes"`
	}
	if len(resp.Payload) > 0 {
		_ = json.Unmarshal(resp.Payload, &out)
	}
	return out.FreedBytes, err
}

// DeleteElevatedTreesElevated 经单次 UAC 提权批量清理白名单系统缓存目录树（完整透传过滤、递归、排除路径与删除方式）。
func DeleteElevatedTreesElevated(ctx context.Context, specs []ElevatedTreeRequest) (winfs.DeleteStats, error) {
	wire := make([]elevatedTreeSpec, 0, len(specs))
	for _, s := range specs {
		wire = append(wire, elevatedTreeSpec{
			AllowedRoot:  s.AllowedRoot,
			TargetPath:   s.TargetPath,
			Patterns:     s.Patterns,
			Recurse:      s.Recurse,
			OlderHours:   s.OlderHours,
			KeepRoot:     s.KeepRoot,
			DeleteMode:   s.DeleteMode,
			ExcludePaths: s.ExcludePaths,
		})
	}
	raw, _ := json.Marshal(deleteElevatedTreesPayload{Specs: wire})
	resp, err := winelev.Execute(ctx, winelev.Request{
		Op:        OpDeleteElevatedTrees,
		Payload:   raw,
		TimeoutMS: 180_000,
	})
	var stats winfs.DeleteStats
	if len(resp.Payload) > 0 {
		_ = json.Unmarshal(resp.Payload, &stats)
	}
	return stats, err
}

// RunDISMComponentCleanupElevated 经单次 UAC 提权执行 DISM /StartComponentCleanup。
func RunDISMComponentCleanupElevated(ctx context.Context, resetBase bool) error {
	raw, _ := json.Marshal(dismPayload{ResetBase: resetBase})
	_, err := winelev.Execute(ctx, winelev.Request{
		Op:        OpDISMComponentCleanup,
		Payload:   raw,
		TimeoutMS: 600_000,
	})
	return err
}

// ElevatedTreeRequest 描述提交给提权批处理的单个白名单目录清理请求。
type ElevatedTreeRequest struct {
	AllowedRoot  string
	TargetPath   string
	Patterns     []string
	Recurse      bool
	OlderHours   int
	KeepRoot     bool
	DeleteMode   string
	ExcludePaths []string
}
