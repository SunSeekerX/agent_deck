//go:build !windows

package drivermgr

import "errors"

// OpenExternalURL 在非 Windows 平台返回不支持。
func OpenExternalURL(_ string) error {
	return errors.New("not supported on this platform")
}

// OpenLocalPath 在非 Windows 平台返回不支持。
func OpenLocalPath(_ string) error {
	return errors.New("not supported on this platform")
}
