//go:build windows

package registry

import (
	"fmt"
	"os"
	"time"

	"agent_deck/internal/kit/i18n"
	"golang.org/x/sys/windows"
)

type verifiedReloadProcess struct {
	pid    int
	handle windows.Handle
}

var terminateReloadProcess = windows.TerminateProcess

// 身份校验、窗口关闭、强制终止和退出等待始终持有同一个进程句柄。
func openVerifiedReloadProcesses(client AffectedRunningClient, terminate bool) ([]verifiedReloadProcess, error) {
	rights := uint32(windows.PROCESS_QUERY_LIMITED_INFORMATION | windows.SYNCHRONIZE)
	if terminate {
		rights |= windows.PROCESS_TERMINATE
	}
	var result []verifiedReloadProcess
	fail := func(err error) ([]verifiedReloadProcess, error) {
		closeReloadProcesses(result)
		return nil, err
	}
	seen := make(map[int]bool, len(client.PIDs))
	for _, pid := range client.PIDs {
		if pid <= 0 || pid == os.Getpid() {
			return fail(fmt.Errorf("refusing invalid or self PID %d", pid))
		}
		if seen[pid] {
			continue
		}
		seen[pid] = true
		h, err := windows.OpenProcess(rights, false, uint32(pid))
		if err == windows.ERROR_INVALID_PARAMETER {
			continue
		}
		if err != nil {
			return fail(fmt.Errorf("cannot inspect %s PID %d: %w", client.DisplayName, pid, err))
		}
		process := verifiedReloadProcess{pid: pid, handle: h}
		exited, err := reloadProcessExited(process)
		if err != nil {
			windows.CloseHandle(h)
			return fail(err)
		}
		if exited {
			windows.CloseHandle(h)
			continue
		}
		var created, ended, kernel, user windows.Filetime
		if err := windows.GetProcessTimes(h, &created, &ended, &kernel, &user); err != nil {
			windows.CloseHandle(h)
			return fail(fmt.Errorf("cannot read creation time for PID %d: %w", pid, err))
		}
		liveFT := filetimeToUint64(created)
		expectedFT := client.PIDFiletimes[pid]
		if client.DaemonFiletime != 0 && len(client.PIDs) == 1 {
			expectedFT = client.DaemonFiletime
		}
		matches := false
		if expectedFT != 0 {
			matches = liveFT == expectedFT
		} else if expected := client.PIDStartTimes[pid]; !expected.IsZero() {
			matches = parseWindowsFiletimeToTime(liveFT).Equal(expected)
		} else {
			windows.CloseHandle(h)
			return fail(fmt.Errorf("cannot verify original identity of %s PID %d; re-check processes", client.DisplayName, pid))
		}
		if !matches {
			// PID 已由另一个实例复用，原实例已退出；绝不对新实例发送信号。
			windows.CloseHandle(h)
			continue
		}
		result = append(result, process)
	}
	return result, nil
}

func closeReloadProcesses(processes []verifiedReloadProcess) {
	for _, process := range processes {
		windows.CloseHandle(process.handle)
	}
}

func reloadProcessExited(process verifiedReloadProcess) (bool, error) {
	status, err := windows.WaitForSingleObject(process.handle, 0)
	if err != nil {
		return false, fmt.Errorf("cannot check PID %d: %w", process.pid, err)
	}
	return status == windows.WAIT_OBJECT_0, nil
}

func waitReloadProcesses(processes []verifiedReloadProcess, timeout time.Duration) (bool, error) {
	deadline := time.Now().Add(timeout)
	for {
		allExited := true
		for _, process := range processes {
			exited, err := reloadProcessExited(process)
			if err != nil {
				return false, err
			}
			allExited = allExited && exited
		}
		if allExited || !time.Now().Before(deadline) {
			return allExited, nil
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func stopReloadProcesses(client AffectedRunningClient, processes []verifiedReloadProcess, gracefulWait time.Duration) error {
	if gracefulWait > 0 {
		pids := make([]int, 0, len(processes))
		for _, process := range processes {
			pids = append(pids, process.pid)
		}
		sendCloseToPIDs(pids)
		if exited, err := waitReloadProcesses(processes, gracefulWait); err != nil || exited {
			return err
		}
	}
	var firstErr error
	for _, process := range processes {
		exited, err := reloadProcessExited(process)
		if err == nil && !exited {
			err = terminateReloadProcess(process.handle, 0)
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	exited, err := waitReloadProcesses(processes, 2500*time.Millisecond)
	if err != nil {
		return err
	}
	if !exited {
		if firstErr != nil {
			return fmt.Errorf("failed to terminate %s: %w", client.DisplayName, firstErr)
		}
		return fmt.Errorf("%s did not exit before the deadline", client.DisplayName)
	}
	return nil
}

func reloadClientNotRunning(client AffectedRunningClient) ClientReloadActionResult {
	return ClientReloadActionResult{Success: true, NotRunning: true,
		Message: i18n.Tf("t_client_reload_result_not_running", i18n.Args{"name": client.DisplayName})}
}

func killVerifiedPIDsWindows(client AffectedRunningClient, tryWMClose bool) ClientReloadActionResult {
	processes, err := openVerifiedReloadProcesses(client, true)
	if err != nil {
		return ClientReloadActionResult{Error: err.Error()}
	}
	defer closeReloadProcesses(processes)
	if len(processes) == 0 {
		return reloadClientNotRunning(client)
	}
	var gracefulWait time.Duration
	if tryWMClose {
		gracefulWait = 2500 * time.Millisecond
	}
	if err := stopReloadProcesses(client, processes, gracefulWait); err != nil {
		return ClientReloadActionResult{Error: err.Error()}
	}
	key := "t_client_reload_result_killed"
	if client.ActionMode == ActionKillWorker {
		key = "t_client_reload_result_worker_killed"
	}
	return ClientReloadActionResult{Success: true, Message: i18n.Tf(key, i18n.Args{"name": client.DisplayName, "count": len(processes)})}
}
