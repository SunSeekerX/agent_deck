//go:build windows

package uikit

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	dwmwaWindowCornerPreference = 33
	dwmwaBorderColor            = 34
	dwmwaColorDefault           = 0xFFFFFFFF

	explorerDirShellKey   = `Software\Classes\Directory\shell\AgentDeck`
	explorerDirBgShellKey = `Software\Classes\Directory\Background\shell\AgentDeck`
)

// WindowCornerPreference selects the native Windows 11 DWM outer window corner style.
type WindowCornerPreference uint32

const (
	WindowCornerDefault    WindowCornerPreference = 0
	WindowCornerDoNotRound WindowCornerPreference = 1
	WindowCornerRound      WindowCornerPreference = 2
	WindowCornerRoundSmall WindowCornerPreference = 3
)

var (
	modDwmapi                 = windows.NewLazySystemDLL("dwmapi.dll")
	procDwmSetWindowAttribute = modDwmapi.NewProc("DwmSetWindowAttribute")
)

// SetWindowCornerPreference sets the native Windows 11 DWM outer window corner preference via
// DWMWA_WINDOW_CORNER_PREFERENCE (33). Safely returns an error on pre-Windows 11 builds without side effects.
func SetWindowCornerPreference(hwnd uintptr, pref WindowCornerPreference) error {
	if hwnd == 0 {
		return errors.New("invalid window handle")
	}
	if err := procDwmSetWindowAttribute.Find(); err != nil {
		return err
	}
	val := uint32(pref)
	hr, _, _ := procDwmSetWindowAttribute.Call(
		hwnd,
		uintptr(dwmwaWindowCornerPreference),
		uintptr(unsafe.Pointer(&val)),
		unsafe.Sizeof(val),
	)
	if hr != 0 {
		return fmt.Errorf("DwmSetWindowAttribute(DWMWA_WINDOW_CORNER_PREFERENCE): HRESULT 0x%08X", uint32(hr))
	}
	return nil
}

// SetWindowBorderColor sets the native Windows 11 DWM window border color via DWMWA_BORDER_COLOR (34).
// rgb is specified in 0xRRGGBB order and converted to Win32 COLORREF (0x00BBGGRR); reset restores the system default.
func SetWindowBorderColor(hwnd uintptr, rgb uint32, reset bool) error {
	if hwnd == 0 {
		return errors.New("invalid window handle")
	}
	if err := procDwmSetWindowAttribute.Find(); err != nil {
		return err
	}
	var colorRef uint32
	if reset {
		colorRef = dwmwaColorDefault
	} else {
		r := (rgb >> 16) & 0xFF
		g := (rgb >> 8) & 0xFF
		b := rgb & 0xFF
		colorRef = (b << 16) | (g << 8) | r
	}
	hr, _, _ := procDwmSetWindowAttribute.Call(
		hwnd,
		uintptr(dwmwaBorderColor),
		uintptr(unsafe.Pointer(&colorRef)),
		unsafe.Sizeof(colorRef),
	)
	if hr != 0 {
		return fmt.Errorf("DwmSetWindowAttribute(DWMWA_BORDER_COLOR): HRESULT 0x%08X", uint32(hr))
	}
	return nil
}

// RegisterExplorerContextMenu registers the per-user (HKCU, UAC-free) Windows Explorer context menu entries
// for both folders and folder backgrounds, launching: "<exePath>" term new-tab -d "%V".
func RegisterExplorerContextMenu(exePath, label string) error {
	exe := strings.Trim(strings.TrimSpace(exePath), `"`)
	if exe == "" {
		resolved, err := os.Executable()
		if err != nil || strings.TrimSpace(resolved) == "" {
			return fmt.Errorf("resolve executable path: %w", err)
		}
		exe = resolved
	}
	caption := strings.TrimSpace(label)
	if caption == "" {
		caption = "Open in AgentDeck"
	}
	cmd := fmt.Sprintf("\"%s\" term new-tab -d \"%%V\"", exe)
	iconVal := exe + ",0"

	for _, baseKey := range []string{explorerDirShellKey, explorerDirBgShellKey} {
		if err := writeExplorerMenuKey(baseKey, caption, iconVal, cmd); err != nil {
			return err
		}
	}
	return nil
}

func writeExplorerMenuKey(baseKey, caption, iconVal, cmd string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, baseKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	if err := k.SetStringValue("", caption); err != nil {
		_ = k.Close()
		return err
	}
	if err := k.SetStringValue("Icon", iconVal); err != nil {
		_ = k.Close()
		return err
	}
	if err := k.Close(); err != nil {
		return err
	}

	cmdKey, _, err := registry.CreateKey(registry.CURRENT_USER, baseKey+`\command`, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer cmdKey.Close()
	return cmdKey.SetStringValue("", cmd)
}

// UnregisterExplorerContextMenu removes the per-user Windows Explorer context menu entries idempotently.
func UnregisterExplorerContextMenu() error {
	for _, baseKey := range []string{explorerDirShellKey, explorerDirBgShellKey} {
		if err := registry.DeleteKey(registry.CURRENT_USER, baseKey+`\command`); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return err
		}
		if err := registry.DeleteKey(registry.CURRENT_USER, baseKey); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return err
		}
	}
	return nil
}

// IsExplorerContextMenuRegistered reports whether both per-user Explorer context menu command entries are present.
func IsExplorerContextMenuRegistered() bool {
	for _, baseKey := range []string{explorerDirShellKey, explorerDirBgShellKey} {
		k, err := registry.OpenKey(registry.CURRENT_USER, baseKey+`\command`, registry.QUERY_VALUE)
		if err != nil {
			return false
		}
		val, _, verr := k.GetStringValue("")
		_ = k.Close()
		if verr != nil || strings.TrimSpace(val) == "" {
			return false
		}
	}
	return true
}
