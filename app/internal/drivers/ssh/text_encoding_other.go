//go:build !windows

package sshcore

func systemANSIEncoding() string {
	return ""
}
