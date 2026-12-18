//go:build windows

package disklens

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	hrOK                      = uintptr(0x00000000)
	hrAccessDenied            = uintptr(0x80070005)
	hrNoInterface             = uintptr(0x80004002)
	hrCopyEngineUserCancelled = uintptr(0x80270000)
	sigdnFileSysPath          = uintptr(0x80058000)
)

var (
	procRtlMoveMemory          = kernel32DiskDLL.NewProc("RtlMoveMemory")
	procLstrlenW               = kernel32DiskDLL.NewProc("lstrlenW")
	iidIUnknownLocal           = windows.GUID{Data1: 0x00000000, Data2: 0x0000, Data3: 0x0000, Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidFileOpProgressSinkLocal = windows.GUID{Data1: 0x04B0F1A7, Data2: 0x9490, Data3: 0x44BC, Data4: [8]byte{0x96, 0xE1, 0x42, 0x96, 0xA3, 0x12, 0x52, 0xE2}}
)

type fileOpProgressSinkVtbl struct {
	queryInterface   uintptr
	addRef           uintptr
	release          uintptr
	startOperations  uintptr
	finishOperations uintptr
	preRenameItem    uintptr
	postRenameItem   uintptr
	preMoveItem      uintptr
	postMoveItem     uintptr
	preCopyItem      uintptr
	postCopyItem     uintptr
	preDeleteItem    uintptr
	postDeleteItem   uintptr
	preNewItem       uintptr
	postNewItem      uintptr
	updateProgress   uintptr
	resetTimer       uintptr
	pauseTimer       uintptr
	resumeTimer      uintptr
}

// comRecycleSinkObject 固定内存布局的 COM IFileOperationProgressSink 对象（前 8 字节为 vtbl 指针）。
type comRecycleSinkObject struct {
	vtbl *fileOpProgressSinkVtbl
}

type comRecycleSinkState struct {
	ctx             context.Context
	tracker         *deleteProgressTracker
	requireIdentity bool
	collidingFold   map[string]bool
	expectedExact   map[string]*DeleteTargetIdentity
	expectedFold    map[string]*DeleteTargetIdentity
	itemIdxExact    map[string]int
	itemIdxFold     map[string]int
	refCount        atomic.Int32
	cancelled       atomic.Bool
	guardFailed     atomic.Bool
	syntheticSeq    atomic.Int32

	mu            sync.Mutex
	mismatchExact map[string]bool
	mismatchFold  map[string]bool
	itemHRExact   map[string]int32
	itemHRFold    map[string]int32
}

var (
	comRecycleSinkOnce sync.Once
	comRecycleSinkVtbl fileOpProgressSinkVtbl
	comRecycleSinkMap  sync.Map // map[uintptr]*comRecycleSinkState（以已 Pin 的 COM this 地址为键，避免回调内指针转换）
)

func lookupRecycleSinkState(thisPtr uintptr) *comRecycleSinkState {
	if thisPtr == 0 {
		return nil
	}
	if v, ok := comRecycleSinkMap.Load(thisPtr); ok {
		return v.(*comRecycleSinkState)
	}
	return nil
}

// shellItemFileSysPath 安全读取 COM IShellItem::GetDisplayName(SIGDN_FILESYSPATH)，全程不执行 Go unsafe.Pointer(uintptr) 转换。
func shellItemFileSysPath(psiItem uintptr) (string, bool) {
	if psiItem == 0 {
		return "", false
	}
	var vtblPtr uintptr
	_, _, _ = procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&vtblPtr)), psiItem, unsafe.Sizeof(vtblPtr))
	runtime.KeepAlive(&vtblPtr)
	if vtblPtr == 0 {
		return "", false
	}
	var getDisplayNameFn uintptr
	_, _, _ = procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&getDisplayNameFn)), vtblPtr+5*unsafe.Sizeof(uintptr(0)), unsafe.Sizeof(getDisplayNameFn))
	runtime.KeepAlive(&getDisplayNameFn)
	if getDisplayNameFn == 0 {
		return "", false
	}
	var psz uintptr
	hr, _, _ := syscall.SyscallN(getDisplayNameFn, psiItem, sigdnFileSysPath, uintptr(unsafe.Pointer(&psz)))
	runtime.KeepAlive(&psz)
	if int32(hr) < 0 || psz == 0 {
		return "", false
	}
	defer procCoTaskMemFree.Call(psz)
	n, _, _ := procLstrlenW.Call(psz)
	if n == 0 || n > 32768 {
		return "", false
	}
	buf := make([]uint16, n)
	_, _, _ = procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&buf[0])), psz, n*2)
	runtime.KeepAlive(buf)
	return filepath.Clean(windows.UTF16ToString(buf)), true
}

func checkRecycleSinkCancel(thisPtr uintptr) uintptr {
	st := lookupRecycleSinkState(thisPtr)
	if st != nil && st.ctx != nil && st.ctx.Err() != nil {
		st.cancelled.Store(true)
		return hrCopyEngineUserCancelled
	}
	return hrOK
}

func initRecycleSinkVtbl() {
	comRecycleSinkOnce.Do(func() {
		noop1 := syscall.NewCallback(func(this uintptr) uintptr {
			return checkRecycleSinkCancel(this)
		})
		noop2 := syscall.NewCallback(func(this, _ uintptr) uintptr {
			return hrOK
		})
		noop3 := syscall.NewCallback(func(this, _, _ uintptr) uintptr {
			return checkRecycleSinkCancel(this)
		})
		noop4 := syscall.NewCallback(func(this, _, _, _ uintptr) uintptr {
			return checkRecycleSinkCancel(this)
		})
		noop5 := syscall.NewCallback(func(this, _, _, _, _ uintptr) uintptr {
			return checkRecycleSinkCancel(this)
		})
		noop6 := syscall.NewCallback(func(this, _, _, _, _, _ uintptr) uintptr {
			return checkRecycleSinkCancel(this)
		})
		noop7 := syscall.NewCallback(func(this, _, _, _, _, _, _ uintptr) uintptr {
			return checkRecycleSinkCancel(this)
		})

		comRecycleSinkVtbl = fileOpProgressSinkVtbl{
			queryInterface: syscall.NewCallback(func(this, riid, ppv uintptr) uintptr {
				if ppv == 0 || riid == 0 {
					return hrNoInterface
				}
				var g windows.GUID
				_, _, _ = procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&g)), riid, unsafe.Sizeof(g))
				runtime.KeepAlive(&g)
				if g == iidIUnknownLocal || g == iidFileOpProgressSinkLocal {
					outPtr := this
					_, _, _ = procRtlMoveMemory.Call(ppv, uintptr(unsafe.Pointer(&outPtr)), unsafe.Sizeof(outPtr))
					runtime.KeepAlive(&outPtr)
					if st := lookupRecycleSinkState(this); st != nil {
						st.refCount.Add(1)
					}
					return hrOK
				}
				var zero uintptr
				_, _, _ = procRtlMoveMemory.Call(ppv, uintptr(unsafe.Pointer(&zero)), unsafe.Sizeof(zero))
				runtime.KeepAlive(&zero)
				return hrNoInterface
			}),
			addRef: syscall.NewCallback(func(this uintptr) uintptr {
				if st := lookupRecycleSinkState(this); st != nil {
					return uintptr(st.refCount.Add(1))
				}
				return 1
			}),
			release: syscall.NewCallback(func(this uintptr) uintptr {
				if st := lookupRecycleSinkState(this); st != nil {
					r := st.refCount.Add(-1)
					if r < 0 {
						r = 0
					}
					return uintptr(r)
				}
				return 0
			}),
			startOperations:  noop1,
			finishOperations: noop2,
			preRenameItem:    noop4,
			postRenameItem:   noop6,
			preMoveItem:      noop5,
			postMoveItem:     noop7,
			preCopyItem:      noop5,
			postCopyItem:     noop7,
			preDeleteItem: syscall.NewCallback(func(this, _, psiItem uintptr) uintptr {
				st := lookupRecycleSinkState(this)
				if st == nil {
					return hrAccessDenied
				}
				if st.ctx != nil && st.ctx.Err() != nil {
					st.cancelled.Store(true)
					return hrCopyEngineUserCancelled
				}
				if !st.requireIdentity && len(st.expectedExact) == 0 {
					return hrOK
				}
				itemPath, ok := shellItemFileSysPath(psiItem)
				if !ok {
					st.guardFailed.Store(true)
					return hrAccessDenied
				}
				id, known := st.expectedExact[itemPath]
				if !known || id == nil || !id.Valid || id.Missing || id.CaptureErr {
					st.guardFailed.Store(true)
					return hrAccessDenied
				}
				if err := verifyWinPathIdentityStrict(itemPath, id, true); err != nil {
					st.mu.Lock()
					if st.mismatchExact == nil {
						st.mismatchExact = make(map[string]bool)
					}
					st.mismatchExact[itemPath] = true
					st.mu.Unlock()
					return hrAccessDenied
				}
				return hrOK
			}),
			postDeleteItem: syscall.NewCallback(func(this, _, psiItem, hrDelete, _ uintptr) uintptr {
				st := lookupRecycleSinkState(this)
				if st == nil {
					return hrOK
				}
				hrVal := int32(hrDelete)
				var matchedIdx = -1
				if psiItem != 0 {
					if itemPath, ok := shellItemFileSysPath(psiItem); ok {
						fold := strings.ToLower(itemPath)
						st.mu.Lock()
						if st.itemHRExact == nil {
							st.itemHRExact = make(map[string]int32, 8)
							st.itemHRFold = make(map[string]int32, 8)
						}
						st.itemHRExact[itemPath] = hrVal
						if !st.collidingFold[fold] {
							st.itemHRFold[fold] = hrVal
						}
						st.mu.Unlock()
						if idx, exists := st.itemIdxExact[itemPath]; exists {
							matchedIdx = idx
						} else if !st.collidingFold[fold] {
							if idx, exists := st.itemIdxFold[fold]; exists {
								matchedIdx = idx
							}
						}
					}
				}
				if hrVal == 0 && st.tracker != nil {
					if matchedIdx >= 0 {
						st.tracker.markRecycled(matchedIdx)
						st.tracker.markItemDoneOnce(matchedIdx)
					} else if len(st.itemIdxExact) == 0 {
						st.tracker.markItemDoneOnce(int(st.syntheticSeq.Add(1) - 1))
					}
				}
				if st.ctx != nil && st.ctx.Err() != nil {
					st.cancelled.Store(true)
					return hrCopyEngineUserCancelled
				}
				return hrOK
			}),
			preNewItem:     noop4,
			postNewItem:    noop7,
			updateProgress: noop3,
			resetTimer:     noop1,
			pauseTimer:     noop1,
			resumeTimer:    noop1,
		}
	})
}

type pinnedRecycleSink struct {
	obj    *comRecycleSinkObject
	addr   uintptr
	state  *comRecycleSinkState
	pinner runtime.Pinner
}

func newPinnedRecycleSink(
	ctx context.Context,
	tracker *deleteProgressTracker,
	cleanPaths []string,
	trackerIndices []int,
	expected []*DeleteTargetIdentity,
	requireIdentity bool,
) *pinnedRecycleSink {
	initRecycleSinkVtbl()
	st := &comRecycleSinkState{
		ctx:             ctx,
		tracker:         tracker,
		requireIdentity: requireIdentity,
	}
	if len(cleanPaths) > 0 {
		st.itemIdxExact = make(map[string]int, len(cleanPaths))
		st.itemIdxFold = make(map[string]int, len(cleanPaths))
		st.expectedExact = make(map[string]*DeleteTargetIdentity, len(cleanPaths))
		st.expectedFold = make(map[string]*DeleteTargetIdentity, len(cleanPaths))
		foldCount := make(map[string]int, len(cleanPaths))
		for _, p := range cleanPaths {
			foldCount[strings.ToLower(filepath.Clean(p))]++
		}
		for k, cnt := range foldCount {
			if cnt > 1 {
				if st.collidingFold == nil {
					st.collidingFold = make(map[string]bool, 4)
				}
				st.collidingFold[k] = true
			}
		}
		for i, p := range cleanPaths {
			cp := filepath.Clean(p)
			fold := strings.ToLower(cp)
			tIdx := i
			if i < len(trackerIndices) {
				tIdx = trackerIndices[i]
			}
			st.itemIdxExact[cp] = tIdx
			if !st.collidingFold[fold] {
				st.itemIdxFold[fold] = tIdx
			}
			if i < len(expected) && expected[i] != nil {
				st.expectedExact[cp] = expected[i]
				if !st.collidingFold[fold] {
					st.expectedFold[fold] = expected[i]
				}
			}
		}
	}
	st.refCount.Store(1)

	obj := &comRecycleSinkObject{
		vtbl: &comRecycleSinkVtbl,
	}
	ps := &pinnedRecycleSink{
		obj:   obj,
		state: st,
	}
	ps.pinner.Pin(obj)
	ps.pinner.Pin(&comRecycleSinkVtbl)
	ps.addr = uintptr(unsafe.Pointer(obj))
	comRecycleSinkMap.Store(ps.addr, st)
	return ps
}

func (ps *pinnedRecycleSink) ptr() uintptr {
	if ps == nil {
		return 0
	}
	return ps.addr
}

func (ps *pinnedRecycleSink) wasCancelled() bool {
	return ps != nil && ps.state != nil && ps.state.cancelled.Load()
}

func (ps *pinnedRecycleSink) wasMismatched(cleanPath string) bool {
	if ps == nil || ps.state == nil {
		return false
	}
	cp := filepath.Clean(cleanPath)
	fold := strings.ToLower(cp)
	ps.state.mu.Lock()
	defer ps.state.mu.Unlock()
	if ps.state.mismatchExact[cp] {
		return true
	}
	if ps.state.collidingFold[fold] {
		return false
	}
	return ps.state.mismatchFold[fold]
}

func (ps *pinnedRecycleSink) itemResult(cleanPath string) (int32, bool) {
	if ps == nil || ps.state == nil {
		return 0, false
	}
	cp := filepath.Clean(cleanPath)
	fold := strings.ToLower(cp)
	ps.state.mu.Lock()
	defer ps.state.mu.Unlock()
	if hr, ok := ps.state.itemHRExact[cp]; ok {
		return hr, true
	}
	if ps.state.collidingFold[fold] {
		return 0, false
	}
	if hr, ok := ps.state.itemHRFold[fold]; ok {
		return hr, true
	}
	return 0, false
}

func (ps *pinnedRecycleSink) close() {
	if ps == nil {
		return
	}
	if ps.addr != 0 {
		comRecycleSinkMap.Delete(ps.addr)
	}
	ps.pinner.Unpin()
}
