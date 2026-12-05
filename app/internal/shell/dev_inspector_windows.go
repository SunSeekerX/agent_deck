//go:build windows && !mygo_noinspector

package shell

import (
	"os"
	"strings"
	"time"
	"unsafe"

	"github.com/egoist/mygo"
	"golang.org/x/sys/windows"
)

var (
	procDevGetKeyState   = trayUser32.NewProc("GetKeyState")
	procDevMapVirtualKey = trayUser32.NewProc("MapVirtualKeyW")
)

func shouldAutoOpenDevInspector(opts Options, envDisable string) bool {
	return opts.DevMode && !opts.DisableDesktop && strings.TrimSpace(envDisable) != "1"
}

func (a *App) openDevInspectorOnce() {
	if !a.devInspectorOpened && a.win != nil && shouldAutoOpenDevInspector(a.opts, os.Getenv("AGENT_DECK_NO_INSPECTOR")) {
		a.devInspectorOpened = true
		a.scheduleDevInspectorTrigger(0)
	}
}

func (a *App) scheduleDevInspectorTrigger(attempt int) {
	if attempt >= 15 {
		return
	}
	go func() {
		time.Sleep(pick(attempt == 0, 40*time.Millisecond, 80*time.Millisecond))
		mygo.RunOnMain(func() {
			if a.quitting || a.win == nil || a.win.IsDestroyed() {
				return
			}
			for _, vk := range []uintptr{0x11, 0x10, 0x12, 0x5B, 0x5C} {
				if st, _, _ := procDevGetKeyState.Call(vk); int16(st) < 0 {
					a.scheduleDevInspectorTrigger(attempt + 1)
					return
				}
			}
			cls, err := windows.UTF16PtrFromString("MyGoSurface")
			if err != nil {
				return
			}
			surface, _, _ := procTrayFindWindowExW.Call(a.win.NativeHandle(), 0, uintptr(unsafe.Pointer(cls)), 0)
			if surface == 0 {
				a.scheduleDevInspectorTrigger(attempt + 1)
				return
			}
			scan, _, _ := procDevMapVirtualKey.Call(0x7B, 0)
			down := (pick(scan != 0, scan, uintptr(0x58)) << 16) | 1
			_, _, _ = procTrayPostMessageW.Call(surface, 0x0100, 0x7B, down)
			_, _, _ = procTrayPostMessageW.Call(surface, 0x0101, 0x7B, down|(1<<30)|(1<<31))
		})
	}()
}
