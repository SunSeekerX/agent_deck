package shell

import (
	"math"

	"github.com/egoist/mygo"
)

func matchDisplayIndex(bounds mygo.Rectangle, hasBounds bool, displays []mygo.Display) (target, primary int) {
	target, primary = -1, -1
	for i, best := 0, 0.0; i < len(displays); i++ {
		if d := displays[i]; d.WorkArea.Width > 0 && d.WorkArea.Height > 0 {
			if primary < 0 || d.Primary {
				primary = i
			}
			if hasBounds && bounds.Width > 0 && bounds.Height > 0 {
				if area := windowRectOverlap(bounds, d.WorkArea); area > best {
					target, best = i, area
				}
			}
		}
	}
	return target, primary
}

// ClampMinWindowSizeToDisplays clamps minimum window size to the primary display work area.
func ClampMinWindowSizeToDisplays(minW, minH int, displays []mygo.Display) (int, int) {
	return ClampMinWindowSizeForBounds(minW, minH, mygo.Rectangle{}, false, displays)
}

// ClampMinWindowSizeForBounds clamps minimum window size to the display containing winBounds.
func ClampMinWindowSizeForBounds(minW, minH int, winBounds mygo.Rectangle, hasBounds bool, displays []mygo.Display) (int, int) {
	minW, minH = max(minW, 1), max(minH, 1)
	target, primary := matchDisplayIndex(winBounds, hasBounds, displays)
	if target = pick(target >= 0, target, primary); target < 0 {
		return minW, minH
	}
	return min(minW, displays[target].WorkArea.Width), min(minH, displays[target].WorkArea.Height)
}

// FitStartupWindowBounds fits startup window bounds inside an active display work area, centering on primary if detached.
func FitStartupWindowBounds(bounds mygo.Rectangle, hasPosition bool, displays []mygo.Display) (mygo.Rectangle, bool) {
	target, primary := matchDisplayIndex(bounds, hasPosition, displays)
	if primary < 0 {
		return bounds, false
	}
	work := displays[pick(target < 0, primary, target)].WorkArea
	bounds.Width, bounds.Height = min(max(bounds.Width, 1), work.Width), min(max(bounds.Height, 1), work.Height)
	if target < 0 {
		bounds.X, bounds.Y = work.X+(work.Width-bounds.Width)/2, work.Y+(work.Height-bounds.Height)/2
	} else {
		bounds.X, bounds.Y = max(work.X, min(bounds.X, work.X+work.Width-bounds.Width)), max(work.Y, min(bounds.Y, work.Y+work.Height-bounds.Height))
	}
	return bounds, true
}

func windowRectOverlap(a, b mygo.Rectangle) float64 {
	return math.Max(float64(min(a.X+a.Width, b.X+b.Width)-max(a.X, b.X)), 0) * math.Max(float64(min(a.Y+a.Height, b.Y+b.Height)-max(a.Y, b.Y)), 0)
}

type windowPlacementDisplay struct {
	Display     mygo.Display
	PixelBounds mygo.Rectangle
}

func placementWorkspaceToScreen(normal, monitor, work mygo.Rectangle, toolWindow bool) mygo.Rectangle {
	if !toolWindow {
		normal.X, normal.Y = normal.X+work.X-monitor.X, normal.Y+work.Y-monitor.Y
	}
	return normal
}

func placementPixelsToDIPs(normal mygo.Rectangle, displays []windowPlacementDisplay) (mygo.Rectangle, bool) {
	target, largest := -1, 0.0
	for i, d := range displays {
		if normal.Width > 0 && normal.Height > 0 && d.Display.ScaleFactor > 0 {
			if area := windowRectOverlap(normal, d.PixelBounds); area > largest {
				target, largest = i, area
			}
		}
	}
	if target < 0 {
		return mygo.Rectangle{}, false
	}
	d := displays[target]
	toDIP := func(v int) int { return int(math.Floor(float64(v)/d.Display.ScaleFactor + 0.5)) }
	return mygo.Rectangle{X: d.Display.Bounds.X + toDIP(normal.X-d.PixelBounds.X), Y: d.Display.Bounds.Y + toDIP(normal.Y-d.PixelBounds.Y), Width: toDIP(normal.Width), Height: toDIP(normal.Height)}, true
}

func placementRestoresMaximized(showCmd, flags uint32) bool {
	return showCmd == 3 || ((showCmd == 2 || showCmd == 6 || showCmd == 7 || showCmd == 11) && flags&2 != 0)
}
