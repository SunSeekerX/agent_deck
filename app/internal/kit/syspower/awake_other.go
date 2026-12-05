//go:build !windows

package syspower

import "sync"

const (
	esSystemRequired  uintptr = 0x00000001
	esDisplayRequired uintptr = 0x00000002
	esContinuous      uintptr = 0x80000000
)

var (
	awakeMu          sync.Mutex
	awakeActive      bool
	awakeKeepDisplay bool

	setExecutionStateFn = func(uintptr) error { return nil }
)

// SetAwake 在非 Windows 平台为幂等无操作桩，保持与 Windows 侧一致的状态机语义。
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

// ClearAwake 在非 Windows 平台释放本地状态标志（幂等无操作桩）。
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
