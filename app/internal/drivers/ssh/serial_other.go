//go:build !windows

package sshcore

import (
	"io"
	"path/filepath"
	"time"

	"agent_deck/internal/kit/i18n"
)

// ListSerialPorts 在非 Windows 平台扫描常见 USB/ACM 串口设备节点并按数字自然排序
func ListSerialPorts() []SerialPortInfo {
	patterns := []string{"/dev/ttyUSB*", "/dev/ttyACM*", "/dev/cu.usb*"}
	seen := map[string]bool{}
	var out []SerialPortInfo
	for _, pat := range patterns {
		matches, err := filepath.Glob(pat)
		if err != nil {
			continue
		}
		for _, dev := range matches {
			if seen[dev] {
				continue
			}
			seen[dev] = true
			out = append(out, SerialPortInfo{
				Name:   filepath.Base(dev),
				Device: dev,
			})
		}
	}
	sortSerialPorts(out)
	return out
}

// SerialStream 为非 Windows 平台提供与 Windows 一致的流类型签名占位
type SerialStream struct{}

// OpenSerialStream 在非 Windows 平台返回友好的平台不支持错误
func OpenSerialStream(_ SerialConfig) (*SerialStream, error) {
	return nil, i18n.NewError("t_err_ssh_serial_unsupported", "Serial port sessions are currently supported on Windows only", nil, nil)
}

// SetHexView 占位实现以保持跨平台方法集一致
func (s *SerialStream) SetHexView(_ bool) {}

// SendBreak 在非 Windows 平台返回不支持提示
func (s *SerialStream) SendBreak(_ time.Duration) error {
	return i18n.NewError("t_err_ssh_serial_unsupported", "Serial port sessions are currently supported on Windows only", nil, nil)
}

func (s *SerialStream) Read(_ []byte) (int, error)  { return 0, io.EOF }
func (s *SerialStream) Write(_ []byte) (int, error) { return 0, io.ErrClosedPipe }
func (s *SerialStream) Resize(_, _ int) error       { return nil }
func (s *SerialStream) Wait() error                 { return nil }
func (s *SerialStream) Close() error                { return nil }

func detectSystemProxyAddr() string { return "" }
