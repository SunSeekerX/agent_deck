package uistore

import (
	"runtime/debug"
	"sync/atomic"
)

// PanicHandler 接收 uistore 后台任务或落盘队列捕获到的未处理 panic
type PanicHandler func(scope string, recovered any, stack []byte)

var panicHandler atomic.Pointer[PanicHandler]

// SetPanicHandler 注册全局 panic 观测钩子（通常在应用启动阶段桥接到 applog）
func SetPanicHandler(fn PanicHandler) {
	if fn == nil {
		panicHandler.Store(nil)
		return
	}
	panicHandler.Store(&fn)
}

func reportPanic(scope string, recovered any) {
	if hp := panicHandler.Load(); hp != nil && *hp != nil {
		(*hp)(scope, recovered, debug.Stack())
	}
}
