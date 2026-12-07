package winelev

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
)

const (
	// InternalFlag 是主程序在 GUI 初始化前截获内部提权子进程任务的固定参数名。
	InternalFlag = "--internal-elevated-op"

	// OpCreateRestorePoint 是内置白名单操作：通过 srclient.dll 创建 Windows 系统还原点。
	OpCreateRestorePoint = "system.create_restore_point"

	maxFrameBytes = 4 << 20
)

var (
	ErrUserCancelled      = errors.New("uac elevation cancelled by user")
	ErrUnknownOperation   = errors.New("unregistered elevated operation")
	ErrUnsupportedOS      = errors.New("uac elevation is only supported on Windows")
	ErrRestoreDisabled    = errors.New("windows system restore is disabled on this machine")
	ErrRestoreThrottled   = errors.New("windows system restore point was skipped by 24-hour frequency policy")
	ErrInvalidDigest      = errors.New("elevated request digest verification failed")
	ErrInvalidParentPID   = errors.New("elevated pipe server PID verification failed")
)

// Request 描述通过受限 Named Pipe 投递给提权子进程的白名单任务请求。
type Request struct {
	Op        string          `json:"op"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	TimeoutMS int64           `json:"timeoutMs,omitempty"`
}

// Response 描述提权子进程返回的结构化结果。
type Response struct {
	OK             bool            `json:"ok"`
	Payload        json.RawMessage `json:"payload,omitempty"`
	Error          string          `json:"error,omitempty"`
	RebootRequired bool            `json:"rebootRequired,omitempty"`
	ExitCode       int             `json:"exitCode,omitempty"`
}

// Handler 是编译期白名单注册的提权任务处理函数。
type Handler func(ctx context.Context, payload json.RawMessage) (respPayload json.RawMessage, rebootRequired bool, err error)

var (
	handlerMu sync.RWMutex
	handlers  = map[string]Handler{}
)

// RegisterHandler 注册一条白名单提权操作处理器（严禁提供任意命令执行入口）。
func RegisterHandler(op string, fn Handler) {
	key := strings.TrimSpace(op)
	if key == "" || fn == nil {
		return
	}
	handlerMu.Lock()
	handlers[key] = fn
	handlerMu.Unlock()
}

func lookupHandler(op string) (Handler, bool) {
	handlerMu.RLock()
	fn, ok := handlers[strings.TrimSpace(op)]
	handlerMu.RUnlock()
	return fn, ok
}

// RegisteredOps 返回当前所有已注册白名单操作名（仅用于诊断与单测）。
func RegisteredOps() []string {
	handlerMu.RLock()
	out := make([]string, 0, len(handlers))
	for k := range handlers {
		out = append(out, k)
	}
	handlerMu.RUnlock()
	return out
}

// DispatchLocal 在当前进程内执行已注册的白名单处理器（当当前进程已提权或测试注入时调用）。
func DispatchLocal(ctx context.Context, req Request) Response {
	fn, ok := lookupHandler(req.Op)
	if !ok {
		return Response{OK: false, Error: fmt.Sprintf("%s: %s", ErrUnknownOperation.Error(), req.Op), ExitCode: 1}
	}
	out, reboot, err := fn(ctx, req.Payload)
	if err != nil {
		return Response{
			OK:             false,
			Payload:        out,
			Error:          err.Error(),
			RebootRequired: reboot,
			ExitCode:       1,
		}
	}
	return Response{
		OK:             true,
		Payload:        out,
		RebootRequired: reboot,
		ExitCode:       0,
	}
}

// Execute 执行一项需要管理员权限的白名单任务：若当前进程已提权则直跑，否则经单次 UAC + 受限 Named Pipe 交付。
func Execute(ctx context.Context, req Request) (Response, error) {
	if _, ok := lookupHandler(req.Op); !ok {
		return Response{}, fmt.Errorf("%w: %s", ErrUnknownOperation, req.Op)
	}
	if IsElevated() {
		resp := DispatchLocal(ctx, req)
		if !resp.OK {
			return resp, errors.New(resp.Error)
		}
		return resp, nil
	}
	return executeElevated(ctx, req)
}
