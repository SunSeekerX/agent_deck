//go:build !windows

package winopt

import (
	"context"
	"errors"
)

// RunReadOnlyScan 在非 Windows 平台上返回不支持提示。
func RunReadOnlyScan(_ context.Context, _ ScanOptions) (DiagnosticReport, error) {
	return DiagnosticReport{}, errors.New("windows health diagnostic is only supported on Windows")
}
