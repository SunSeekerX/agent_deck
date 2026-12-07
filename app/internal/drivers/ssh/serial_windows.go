//go:build windows

package sshcore

import (
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"agent_deck/internal/kit/i18n"
	"golang.org/x/sys/windows"
	winreg "golang.org/x/sys/windows/registry"
)

var (
	kernel32SerialDLL       = windows.NewLazySystemDLL("kernel32.dll")
	procGetCommState        = kernel32SerialDLL.NewProc("GetCommState")
	procSetCommState        = kernel32SerialDLL.NewProc("SetCommState")
	procSetCommTimeouts     = kernel32SerialDLL.NewProc("SetCommTimeouts")
	procPurgeComm           = kernel32SerialDLL.NewProc("PurgeComm")
	procSetCommBreak        = kernel32SerialDLL.NewProc("SetCommBreak")
	procClearCommBreak      = kernel32SerialDLL.NewProc("ClearCommBreak")
	procGetOverlappedResult = kernel32SerialDLL.NewProc("GetOverlappedResult")
)

const (
	winDCBFlagBinary        uint32 = 0x0001
	winDCBFlagParity        uint32 = 0x0002
	winDCBFlagOutxCtsFlow   uint32 = 0x0004
	winDCBFlagDtrEnable     uint32 = 0x0010
	winDCBFlagOutX          uint32 = 0x0100
	winDCBFlagInX           uint32 = 0x0200
	winDCBFlagRtsEnable     uint32 = 0x1000
	winDCBFlagRtsHandshake  uint32 = 0x2000
	winPurgeAll             uint32 = 0x000F
	winNoParity             byte   = 0
	winOddParity            byte   = 1
	winEvenParity           byte   = 2
	winOneStopBit           byte   = 0
	winTwoStopBits          byte   = 2
	winXonChar              byte   = 0x11
	winXoffChar             byte   = 0x13
)

// winDCB 严格对应 Win32 DCB 结构体布局（28 字节）
type winDCB struct {
	DCBlength  uint32
	BaudRate   uint32
	Flags      uint32
	wReserved  uint16
	XonLim     uint16
	XoffLim    uint16
	ByteSize   byte
	Parity     byte
	StopBits   byte
	XonChar    byte
	XoffChar   byte
	ErrorChar  byte
	EofChar    byte
	EvtChar    byte
	wReserved1 uint16
}

// winCommTimeouts 严格对应 Win32 COMMTIMEOUTS 结构体布局（20 字节）
type winCommTimeouts struct {
	ReadIntervalTimeout         uint32
	ReadTotalTimeoutMultiplier  uint32
	ReadTotalTimeoutConstant    uint32
	WriteTotalTimeoutMultiplier uint32
	WriteTotalTimeoutConstant   uint32
}

// ListSerialPorts 通过注册表零子进程枚举本机可用 COM 串口并按数字自然排序
func ListSerialPorts() []SerialPortInfo {
	k, err := winreg.OpenKey(winreg.LOCAL_MACHINE, `HARDWARE\DEVICEMAP\SERIALCOMM`, winreg.QUERY_VALUE)
	if err != nil {
		return nil
	}
	defer k.Close()

	names, err := k.ReadValueNames(0)
	if err != nil || len(names) == 0 {
		return nil
	}
	out := make([]SerialPortInfo, 0, len(names))
	for _, devName := range names {
		portName, _, verr := k.GetStringValue(devName)
		if verr != nil {
			continue
		}
		portName = strings.TrimSpace(portName)
		if portName == "" {
			continue
		}
		out = append(out, SerialPortInfo{
			Name:   portName,
			Device: strings.TrimSpace(devName),
		})
	}
	sortSerialPorts(out)
	return out
}

// SerialStream 封装 Windows 原生串口句柄并实现交互式终端 5 方法流契约
type SerialStream struct {
	handle  windows.Handle
	stopEv  windows.Handle
	readEv  windows.Handle
	writeEv windows.Handle

	pr *io.PipeReader
	pw *io.PipeWriter

	hexView  atomic.Bool
	closed   atomic.Bool
	writeMu  sync.Mutex
	waitDone chan struct{}
	waitErr  error
}

// OpenSerialStream 使用 kernel32.dll 原生 API 打开并配置 Windows COM 串口会话
func OpenSerialStream(cfg SerialConfig) (*SerialStream, error) {
	portName := strings.TrimSpace(cfg.PortName)
	if portName == "" {
		return nil, i18n.NewError("t_err_ssh_serial_port_empty", "Serial port name cannot be empty", nil, nil)
	}
	devPath := portName
	if !strings.HasPrefix(devPath, `\\.\`) {
		devPath = `\\.\` + portName
	}
	pathPtr, err := windows.UTF16PtrFromString(devPath)
	if err != nil {
		return nil, err
	}

	h, err := windows.CreateFile(
		pathPtr,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		0,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_OVERLAPPED,
		0,
	)
	if err != nil {
		return nil, i18n.NewError("t_err_ssh_serial_open_failed", "Failed to open serial port {port}", i18n.Args{"port": portName}, err)
	}

	if err := configureSerialDCB(h, cfg); err != nil {
		_ = windows.CloseHandle(h)
		return nil, i18n.NewError("t_err_ssh_serial_config_failed", "Failed to configure serial port {port}", i18n.Args{"port": portName}, err)
	}

	timeouts := winCommTimeouts{
		ReadIntervalTimeout:         20,
		ReadTotalTimeoutMultiplier:  0,
		ReadTotalTimeoutConstant:    100,
		WriteTotalTimeoutMultiplier: 0,
		WriteTotalTimeoutConstant:   2000,
	}
	if r, _, cerr := procSetCommTimeouts.Call(uintptr(h), uintptr(unsafe.Pointer(&timeouts))); r == 0 {
		_ = windows.CloseHandle(h)
		return nil, i18n.NewError("t_err_ssh_serial_config_failed", "Failed to configure serial port {port}", i18n.Args{"port": portName}, cerr)
	}
	_, _, _ = procPurgeComm.Call(uintptr(h), uintptr(winPurgeAll))

	stopEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(h)
		return nil, err
	}
	readEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(stopEv)
		_ = windows.CloseHandle(h)
		return nil, err
	}
	writeEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(readEv)
		_ = windows.CloseHandle(stopEv)
		_ = windows.CloseHandle(h)
		return nil, err
	}

	pr, pw := io.Pipe()
	st := &SerialStream{
		handle:   h,
		stopEv:   stopEv,
		readEv:   readEv,
		writeEv:  writeEv,
		pr:       pr,
		pw:       pw,
		waitDone: make(chan struct{}),
	}
	st.hexView.Store(cfg.HexView)
	go st.readLoop()
	return st, nil
}

func configureSerialDCB(h windows.Handle, cfg SerialConfig) error {
	var dcb winDCB
	dcb.DCBlength = uint32(unsafe.Sizeof(dcb))
	if r, _, err := procGetCommState.Call(uintptr(h), uintptr(unsafe.Pointer(&dcb))); r == 0 {
		return fmt.Errorf("GetCommState: %w", err)
	}

	baud := cfg.BaudRate
	if baud <= 0 {
		baud = 115200
	}
	dcb.BaudRate = uint32(baud)

	dataBits := cfg.DataBits
	if dataBits < 5 || dataBits > 8 {
		dataBits = 8
	}
	dcb.ByteSize = byte(dataBits)

	if cfg.StopBits == 2 {
		dcb.StopBits = winTwoStopBits
	} else {
		dcb.StopBits = winOneStopBit
	}

	flags := winDCBFlagBinary | winDCBFlagDtrEnable
	switch strings.ToLower(strings.TrimSpace(cfg.Parity)) {
	case "odd":
		dcb.Parity = winOddParity
		flags |= winDCBFlagParity
	case "even":
		dcb.Parity = winEvenParity
		flags |= winDCBFlagParity
	default:
		dcb.Parity = winNoParity
	}

	switch strings.ToLower(strings.TrimSpace(cfg.FlowControl)) {
	case "rtscts":
		flags |= winDCBFlagOutxCtsFlow | winDCBFlagRtsHandshake
	case "xonxoff":
		flags |= winDCBFlagOutX | winDCBFlagInX | winDCBFlagRtsEnable
		dcb.XonChar = winXonChar
		dcb.XoffChar = winXoffChar
	default:
		flags |= winDCBFlagRtsEnable
	}
	dcb.Flags = flags

	if r, _, err := procSetCommState.Call(uintptr(h), uintptr(unsafe.Pointer(&dcb))); r == 0 {
		return fmt.Errorf("SetCommState: %w", err)
	}
	return nil
}

// SetHexView 运行时切换十六进制实时预览输出模式
func (s *SerialStream) SetHexView(enabled bool) {
	if s != nil {
		s.hexView.Store(enabled)
	}
}

// SendBreak 向串口线路发送标准 BREAK 中断脉冲（默认 250ms，范围 50ms..5000ms），常用于路由器/嵌入式 Bootloader 恢复
func (s *SerialStream) SendBreak(duration time.Duration) error {
	if s == nil || s.closed.Load() {
		return io.ErrClosedPipe
	}
	if duration <= 0 {
		duration = 250 * time.Millisecond
	}
	if duration < 50*time.Millisecond {
		duration = 50 * time.Millisecond
	}
	if duration > 5*time.Second {
		duration = 5 * time.Second
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.closed.Load() {
		return io.ErrClosedPipe
	}
	if r, _, err := procSetCommBreak.Call(uintptr(s.handle)); r == 0 {
		return fmt.Errorf("SetCommBreak: %w", err)
	}
	time.Sleep(duration)
	if r, _, err := procClearCommBreak.Call(uintptr(s.handle)); r == 0 {
		return fmt.Errorf("ClearCommBreak: %w", err)
	}
	return nil
}

func (s *SerialStream) readLoop() {
	defer func() {
		close(s.waitDone)
		if s.waitErr != nil {
			_ = s.pw.CloseWithError(s.waitErr)
		} else {
			_ = s.pw.Close()
		}
	}()

	buf := make([]byte, 4096)
	handles := []windows.Handle{s.readEv, s.stopEv}
	var hexOffset uint64

	for !s.closed.Load() {
		_ = windows.ResetEvent(s.readEv)
		ov := &windows.Overlapped{HEvent: s.readEv}
		var n uint32
		err := windows.ReadFile(s.handle, buf, &n, ov)
		if err != nil {
			if errors.Is(err, windows.ERROR_IO_PENDING) {
				ev, werr := windows.WaitForMultipleObjects(handles, false, windows.INFINITE)
				if werr != nil {
					if !s.closed.Load() {
						s.waitErr = werr
					}
					_ = windows.CancelIoEx(s.handle, ov)
					_, _ = getWinOverlappedResult(s.handle, ov, true)
					runtime.KeepAlive(buf)
					return
				}
				if ev == windows.WAIT_OBJECT_0+1 || s.closed.Load() {
					_ = windows.CancelIoEx(s.handle, ov)
					_, _ = getWinOverlappedResult(s.handle, ov, true)
					runtime.KeepAlive(buf)
					return
				}
				var oerr error
				n, oerr = getWinOverlappedResult(s.handle, ov, false)
				runtime.KeepAlive(buf)
				if oerr != nil {
					if errors.Is(oerr, windows.ERROR_OPERATION_ABORTED) || s.closed.Load() {
						return
					}
					s.waitErr = oerr
					return
				}
			} else {
				if errors.Is(err, windows.ERROR_OPERATION_ABORTED) || s.closed.Load() {
					return
				}
				s.waitErr = err
				return
			}
		}
		if n == 0 {
			continue
		}
		chunk := buf[:n]
		if s.hexView.Load() {
			chunk = formatSerialHexChunk(chunk, &hexOffset)
		}
		if _, werr := s.pw.Write(chunk); werr != nil {
			return
		}
	}
}

func (s *SerialStream) Read(p []byte) (int, error) {
	return s.pr.Read(p)
}

func (s *SerialStream) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if s.closed.Load() {
		return 0, io.ErrClosedPipe
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.closed.Load() {
		return 0, io.ErrClosedPipe
	}

	written := 0
	handles := []windows.Handle{s.writeEv, s.stopEv}
	for written < len(p) {
		_ = windows.ResetEvent(s.writeEv)
		ov := &windows.Overlapped{HEvent: s.writeEv}
		sub := p[written:]
		var n uint32
		err := windows.WriteFile(s.handle, sub, &n, ov)
		if err != nil {
			if !errors.Is(err, windows.ERROR_IO_PENDING) {
				return written, err
			}
			ev, werr := windows.WaitForMultipleObjects(handles, false, windows.INFINITE)
			if werr != nil {
				_ = windows.CancelIoEx(s.handle, ov)
				_, _ = getWinOverlappedResult(s.handle, ov, true)
				runtime.KeepAlive(sub)
				return written, werr
			}
			if ev == windows.WAIT_OBJECT_0+1 || s.closed.Load() {
				_ = windows.CancelIoEx(s.handle, ov)
				_, _ = getWinOverlappedResult(s.handle, ov, true)
				runtime.KeepAlive(sub)
				return written, io.ErrClosedPipe
			}
			var oerr error
			n, oerr = getWinOverlappedResult(s.handle, ov, false)
			runtime.KeepAlive(sub)
			if oerr != nil {
				return written, oerr
			}
		}
		if n == 0 {
			return written, io.ErrShortWrite
		}
		written += int(n)
	}
	return written, nil
}

func (s *SerialStream) Resize(_, _ int) error {
	return nil
}

func (s *SerialStream) Wait() error {
	<-s.waitDone
	return s.waitErr
}

func (s *SerialStream) Close() error {
	if !s.closed.CompareAndSwap(false, true) {
		return nil
	}
	_ = windows.SetEvent(s.stopEv)
	_ = s.pw.Close()
	_ = s.pr.Close()

	// 等待读循环与任何在途写操作完全脱离内核句柄后再关闭句柄，防止句柄复用竞争
	<-s.waitDone
	s.writeMu.Lock()
	s.writeMu.Unlock()

	_ = windows.CloseHandle(s.handle)
	_ = windows.CloseHandle(s.readEv)
	_ = windows.CloseHandle(s.writeEv)
	_ = windows.CloseHandle(s.stopEv)
	return nil
}

func getWinOverlappedResult(h windows.Handle, ov *windows.Overlapped, wait bool) (uint32, error) {
	var n uint32
	var waitFlag uintptr
	if wait {
		waitFlag = 1
	}
	r, _, err := procGetOverlappedResult.Call(
		uintptr(h),
		uintptr(unsafe.Pointer(ov)),
		uintptr(unsafe.Pointer(&n)),
		waitFlag,
	)
	if r == 0 {
		return n, err
	}
	return n, nil
}

// detectSystemProxyAddr 读取 Windows 当前用户系统代理配置（零子进程）
func detectSystemProxyAddr() string {
	k, err := winreg.OpenKey(winreg.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, winreg.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()

	enabled, _, err := k.GetIntegerValue("ProxyEnable")
	if err != nil || enabled == 0 {
		return ""
	}
	raw, _, err := k.GetStringValue("ProxyServer")
	if err != nil {
		return ""
	}
	return parseProxyServerSetting(raw)
}
