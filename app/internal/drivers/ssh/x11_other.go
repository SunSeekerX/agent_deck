//go:build !windows

package sshcore

import (
	"errors"
	"net"
	"time"
)

func detectWindowsWSLgX11() (network, addr string, ok bool) {
	return "", "", false
}

func dialWindowsWSLgX11(addr string, timeout time.Duration) (net.Conn, error) {
	_, sockPath, ok := parseWSLgX11Addr(addr)
	if !ok || sockPath == "" {
		return nil, errors.New("invalid WSLg X11 endpoint address")
	}
	return net.DialTimeout("unix", sockPath, timeout)
}
