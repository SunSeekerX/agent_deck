//go:build !windows

package ui

func osClipboardSequenceNumber() uint32 {
	return 0
}
