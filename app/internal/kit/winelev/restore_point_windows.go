//go:build windows

package winelev

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	srclientDLL           = windows.NewLazySystemDLL("srclient.dll")
	procSRSetRestorePoint = srclientDLL.NewProc("SRSetRestorePointW")
)

const (
	eventBeginSystemChange    = 100
	eventEndSystemChange      = 101
	restoreTypeDriverInstall  = 10
	restoreTypeCancelledOp    = 13
	maxRestoreDescRunes       = 255
	errServiceDisabledWindows = 1058
)

// restorePointInfoW 精确对齐 Win32 RESTOREPOINTINFOW (pack(1) 下字段自然对齐：4+4+8+512 = 528 字节)。
type restorePointInfoW struct {
	EventType      uint32
	RestorePtType  uint32
	SequenceNumber int64
	Description    [256]uint16
}

type restorePointPayload struct {
	Description string `json:"description"`
}

func init() {
	RegisterHandler(OpCreateRestorePoint, func(_ context.Context, raw json.RawMessage) (json.RawMessage, bool, error) {
		var p restorePointPayload
		_ = json.Unmarshal(raw, &p)
		if err := CreateSystemRestorePointLocal(p.Description); err != nil {
			return nil, false, err
		}
		return nil, false, nil
	})
}

// CreateSystemRestorePoint 通过原生 srclient.dll!SRSetRestorePointW 创建系统还原点（自动按需走单次提权管道）。
func CreateSystemRestorePoint(ctx context.Context, description string) error {
	raw, err := json.Marshal(restorePointPayload{Description: strings.TrimSpace(description)})
	if err != nil {
		return err
	}
	_, err = Execute(ctx, Request{
		Op:        OpCreateRestorePoint,
		Payload:   raw,
		TimeoutMS: 90_000,
	})
	return err
}

// CreateSystemRestorePointLocal 在已具备管理员权限的当前进程中直调 srclient.dll 创建系统还原点（零 PowerShell 冷启）。
func CreateSystemRestorePointLocal(description string) error {
	if err := procSRSetRestorePoint.Find(); err != nil {
		return fmt.Errorf("srclient.dll unavailable: %w", err)
	}
	desc := strings.TrimSpace(description)
	if desc == "" {
		desc = "AgentDeck System Checkpoint"
	}
	runes := []rune(desc)
	if len(runes) > maxRestoreDescRunes {
		desc = string(runes[:maxRestoreDescRunes])
	}
	u16, err := windows.UTF16FromString(desc)
	if err != nil {
		return err
	}

	var spec restorePointInfoW
	spec.EventType = eventBeginSystemChange
	spec.RestorePtType = restoreTypeDriverInstall
	copy(spec.Description[:], u16)

	// STATEMGRSTATUS 在 SrRestorePtApi.h 中采用 #pragma pack(push, 1)，固定 12 字节：
	// offset 0: nStatus (uint32), offset 4: llSequenceNumber (int64)
	var statusBuf [12]byte
	r, _, callErr := procSRSetRestorePoint.Call(
		uintptr(unsafe.Pointer(&spec)),
		uintptr(unsafe.Pointer(&statusBuf[0])),
	)
	nStatus := binary.LittleEndian.Uint32(statusBuf[0:4])
	seq := int64(binary.LittleEndian.Uint64(statusBuf[4:12]))
	if r == 0 {
		if nStatus == errServiceDisabledWindows {
			return ErrRestoreDisabled
		}
		if nStatus == 0 && callErr != nil {
			return fmt.Errorf("SRSetRestorePointW begin failed: %w", callErr)
		}
		return fmt.Errorf("SRSetRestorePointW begin failed (status=%d)", nStatus)
	}
	if seq == 0 {
		// Windows 24 小时频控生效时可能返回成功但序列号为 0
		return ErrRestoreThrottled
	}

	var endSpec restorePointInfoW
	endSpec.EventType = eventEndSystemChange
	endSpec.RestorePtType = restoreTypeDriverInstall
	endSpec.SequenceNumber = seq
	var endStatus [12]byte
	r2, _, callErr2 := procSRSetRestorePoint.Call(
		uintptr(unsafe.Pointer(&endSpec)),
		uintptr(unsafe.Pointer(&endStatus[0])),
	)
	if r2 == 0 {
		// 结束失败时尝试取消还原点避免遗留悬空检查点
		endSpec.RestorePtType = restoreTypeCancelledOp
		_, _, _ = procSRSetRestorePoint.Call(
			uintptr(unsafe.Pointer(&endSpec)),
			uintptr(unsafe.Pointer(&endStatus[0])),
		)
		return fmt.Errorf("SRSetRestorePointW end failed: %v", callErr2)
	}
	return nil
}
