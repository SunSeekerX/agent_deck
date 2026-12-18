//go:build !windows

package termkit

// NativeClipboardHasImage 在非 Windows 平台由框架剪贴板接管。
func NativeClipboardHasImage() bool { return false }

// NativeClipboardHasFiles 在非 Windows 平台由框架剪贴板接管。
func NativeClipboardHasFiles() bool { return false }

// ReadNativeClipboardImage 在非 Windows 平台由框架剪贴板接管。
func ReadNativeClipboardImage() (ClipboardImagePayload, bool) {
	return ClipboardImagePayload{}, false
}

// ReadNativeClipboardFiles 在非 Windows 平台由框架剪贴板接管。
func ReadNativeClipboardFiles() ([]string, bool) { return nil, false }
