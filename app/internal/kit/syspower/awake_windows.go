//go:build windows

package syspower

import (
	"fmt"
	"runtime"
	"sync"

	"golang.org/x/sys/windows"
)

const (
	esSystemRequired  uintptr = 0x00000001
	esDisplayRequired uintptr = 0x00000002
	esContinuous      uintptr = 0x80000000
)

var (
	modKernel32                 = windows.NewLazySystemDLL("kernel32.dll")
	procSetThreadExecutionState = modKernel32.NewProc("SetThreadExecutionState")

	awakeMu          sync.Mutex
	awakeActive      bool
	awakeKeepDisplay bool

	awakeWorkerOnce sync.Once
	awakeReqCh      chan awakeWorkerReq

	// setExecutionStateFn 允许单测注入桩函数以验证状态机幂等性而不触碰宿主机电源态
	setExecutionStateFn = setThreadExecutionStateOnLockedThread
)

type awakeWorkerReq struct {
	flags uintptr
	errCh chan error
}

// startAwakeWorker 绑定唯一固定 OS 线程调用 SetThreadExecutionState，
// 确保 SetAwake 与 ClearAwake 始终作用于同一 Windows 线程而不泄漏防休眠锁。
func startAwakeWorker() {
	awakeWorkerOnce.Do(func() {
		ch := make(chan awakeWorkerReq)
		awakeReqCh = ch
		go func() {
			runtime.LockOSThread()
			for req := range ch {
				r1, _, callErr := procSetThreadExecutionState.Call(req.flags)
				if r1 == 0 {
					if callErr != nil && callErr != windows.ERROR_SUCCESS {
						req.errCh <- fmt.Errorf("SetThreadExecutionState(0x%x): %w", req.flags, callErr)
					} else {
						req.errCh <- fmt.Errorf("SetThreadExecutionState(0x%x) failed", req.flags)
					}
					continue
				}
				req.errCh <- nil
			}
		}()
	})
}

func setThreadExecutionStateOnLockedThread(flags uintptr) error {
	startAwakeWorker()
	errCh := make(chan error, 1)
	awakeReqCh <- awakeWorkerReq{flags: flags, errCh: errCh}
	return <-errCh
}

// SetAwake 阻止 Windows 进入系统休眠；keepDisplay 为 true 时同时防止关闭显示器。
// 内部缓存当前状态，重复以相同参数调用直接返回 nil，不触发冗余系统调用。
func SetAwake(keepDisplay bool) error {
	awakeMu.Lock()
	defer awakeMu.Unlock()

	if awakeActive && awakeKeepDisplay == keepDisplay {
		return nil
	}
	flags := esContinuous | esSystemRequired
	if keepDisplay {
		flags |= esDisplayRequired
	}
	if err := setExecutionStateFn(flags); err != nil {
		return err
	}
	awakeActive = true
	awakeKeepDisplay = keepDisplay
	return nil
}

// ClearAwake 释放当前进程持有的系统防休眠执行状态，恢复操作系统正常电源策略（幂等）。
func ClearAwake() error {
	awakeMu.Lock()
	defer awakeMu.Unlock()

	if !awakeActive {
		return nil
	}
	if err := setExecutionStateFn(esContinuous); err != nil {
		return err
	}
	awakeActive = false
	awakeKeepDisplay = false
	return nil
}

// IsAwake 返回当前缓存的防休眠激活状态及是否保持亮屏。
func IsAwake() (active bool, keepDisplay bool) {
	awakeMu.Lock()
	defer awakeMu.Unlock()
	return awakeActive, awakeKeepDisplay
}

func resetAwakeStateForTest() {
	awakeMu.Lock()
	awakeActive = false
	awakeKeepDisplay = false
	awakeMu.Unlock()
}
