package filelock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"agent_deck/internal/kit/i18n"
)

// LockerProcess 描述正在占用目标文件的单个进程信息
type LockerProcess struct {
	PID         uint32 `json:"pid"`
	StartTime   uint64 `json:"startTime,omitempty"` // 进程创建时间戳（Windows FILETIME 64位），用于防止 PID 复用误杀无关进程
	Name        string `json:"name"`
	AppName     string `json:"appName"`
	ExePath     string `json:"exePath,omitempty"`
	ServiceName string `json:"serviceName,omitempty"`
	AppType     string `json:"appType,omitempty"`
	Critical    bool   `json:"critical"`
	IsSelf      bool   `json:"isSelf"`
}

// DisplayLabel 返回用于界面的简洁可读标识
func (p LockerProcess) DisplayLabel() string {
	label := strings.TrimSpace(p.AppName)
	if label == "" {
		label = strings.TrimSpace(p.Name)
	}
	if label == "" {
		label = i18n.T("t_err_filelock_unknown_process")
	}
	if p.Name != "" && !strings.EqualFold(label, p.Name) {
		return fmt.Sprintf("%s (%s · PID %d)", label, p.Name, p.PID)
	}
	return fmt.Sprintf("%s (PID %d)", label, p.PID)
}

// FileLockError 表示文件读写或替换因被其他进程占用而失败
type FileLockError struct {
	Path      string          `json:"path"`
	Operation string          `json:"operation"`
	Err       error           `json:"-"`
	Lockers   []LockerProcess `json:"lockers"`
}

func (e *FileLockError) Error() string {
	base := filepath.Base(e.Path)
	if base == "" {
		base = e.Path
	}
	if len(e.Lockers) == 0 {
		if e.Err != nil {
			return i18n.Tf("t_err_filelock_in_use_with_err", i18n.Args{"file": base, "op": e.Operation, "err": i18n.FormatError(e.Err)})
		}
		return i18n.Tf("t_err_filelock_in_use", i18n.Args{"file": base, "op": e.Operation})
	}
	names := make([]string, 0, len(e.Lockers))
	for _, l := range e.Lockers {
		names = append(names, l.DisplayLabel())
	}
	return i18n.Tf("t_err_filelock_in_use_by", i18n.Args{"file": base, "op": e.Operation, "processes": strings.Join(names, i18n.T("t_err_filelock_list_sep"))})
}

func (e *FileLockError) Unwrap() error {
	return e.Err
}

// TerminateResult 记录结束单个占用进程的结果
type TerminateResult struct {
	PID     uint32 `json:"pid"`
	Name    string `json:"name"`
	Success bool   `json:"success"`
	Skipped bool   `json:"skipped"`
	Error   string `json:"error,omitempty"`
}

// InspectFileLocks 查询当前正在占用指定文件路径的进程列表
func InspectFileLocks(path string) ([]LockerProcess, error) {
	cleaned := filepath.Clean(strings.TrimSpace(path))
	if cleaned == "" || cleaned == "." {
		return nil, nil
	}
	return inspectFileLocksOS(cleaned)
}

// AsFileLockError 从错误链中提取 FileLockError
func AsFileLockError(err error) (*FileLockError, bool) {
	var target *FileLockError
	if errors.As(err, &target) {
		return target, true
	}
	return nil, false
}

// IsSharingOrLockError 判断底层系统错误是否属于文件共享/锁冲突
func IsSharingOrLockError(err error) bool {
	if err == nil {
		return false
	}
	if _, ok := AsFileLockError(err); ok {
		return true
	}
	return isSharingOrLockErrorOS(err)
}

// WrapIfLocked 当文件操作失败且检测到占用进程或共享锁错误时，包装为 FileLockError
func WrapIfLocked(path, operation string, err error) error {
	if err == nil {
		return nil
	}
	if _, ok := AsFileLockError(err); ok {
		return err
	}
	lockers, _ := InspectFileLocks(path)
	if len(lockers) > 0 || isSharingOrLockErrorOS(err) {
		return &FileLockError{
			Path:      path,
			Operation: operation,
			Err:       err,
			Lockers:   lockers,
		}
	}
	return err
}

// TerminateLockers 按精确 PID 结束非受保护的占用进程（默认先温和关闭，force=true 允许强制终止）
func TerminateLockers(lockers []LockerProcess, force bool) []TerminateResult {
	selfPID := uint32(os.Getpid())
	results := make([]TerminateResult, 0, len(lockers))
	seen := map[uint32]bool{}
	for _, proc := range lockers {
		if proc.PID == 0 || seen[proc.PID] {
			continue
		}
		seen[proc.PID] = true
		res := TerminateResult{PID: proc.PID, Name: proc.Name}
		if proc.PID == selfPID || proc.IsSelf {
			res.Skipped = true
			res.Error = i18n.T("t_err_filelock_refuse_self")
			results = append(results, res)
			continue
		}
		if proc.Critical || isProtectedSystemProcess(proc.Name) {
			res.Skipped = true
			res.Error = i18n.T("t_err_filelock_refuse_critical")
			results = append(results, res)
			continue
		}
		if err := terminateProcessByLocker(proc, force); err != nil {
			res.Error = err.Error()
		} else {
			res.Success = true
		}
		results = append(results, res)
	}
	return results
}

func isProtectedSystemProcess(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch lower {
	case "system", "idle", "smss.exe", "csrss.exe", "wininit.exe", "winlogon.exe",
		"services.exe", "lsass.exe", "svchost.exe", "dwm.exe", "explorer.exe",
		"registry", "memcompression", "systemd", "init":
		return true
	default:
		return false
	}
}
