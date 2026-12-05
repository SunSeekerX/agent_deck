//go:build !windows

package shell

import "github.com/egoist/mygo"

func readWindowRestoreBounds(win *mygo.Window) (mygo.Rectangle, bool, bool) {
	if win == nil || win.IsDestroyed() || win.IsMinimized() || win.IsMaximized() || win.IsFullScreen() {
		return mygo.Rectangle{}, false, false
	}
	b := win.Bounds()
	return b, false, b.Width > 0 && b.Height > 0
}
