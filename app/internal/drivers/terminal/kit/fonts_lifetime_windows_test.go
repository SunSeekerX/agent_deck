//go:build windows

package termkit

import (
	"syscall"
	"testing"
	"unsafe"
)

//go:noinline
func fontStackCall(obj *comObject, depth int) uint32 {
	if depth > 0 {
		return fontStackCall(obj, depth-1)
	}
	var value uint32
	vtblCall(obj, 3, uintptr(unsafe.Pointer(&value)))
	return value
}

func TestUIRoundFontOutputPointerLifetime(t *testing.T) {
	cb := syscall.NewCallback(func(_ uintptr, out *uint32) uintptr { *out = 0x12345678; return 0 })
	vt := new(comVtbl)
	vt[3] = cb
	obj := &comObject{vtbl: vt}
	for depth := 0; depth < 160; depth++ {
		result := make(chan uint32, 1)
		go func(n int) { result <- fontStackCall(obj, n) }(depth)
		if got := <-result; got != 0x12345678 {
			t.Fatalf("depth %d: native output lost: %x", depth, got)
		}
	}
}
