//go:build windows

package disklens

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ErrCrossDirectoryShellMenu 表示所选路径跨多个父目录，无法通过单次 IShellFolder::GetUIObjectOf 完整呈现
var ErrCrossDirectoryShellMenu = errors.New("selected paths span multiple directories")

// ShellMenuCustomItem 表示置顶插入到 Windows 原生 Shell 右键菜单中的 AgentDeck 专属命令
type ShellMenuCustomItem struct {
	ID             uint32 // 1..999 保留给 AgentDeck 自定义项
	Label          string
	Disabled       bool
	Checked        bool
	SeparatorAfter bool
}

// ShellMenuResult 表示原生 Shell 右键菜单关闭后的交互结果
type ShellMenuResult struct {
	CustomID      uint32 // >0 表示选中了 AgentDeck 顶部专属项
	InvokedNative bool   // true 表示执行了 Windows 原生 Shell 命令（含 7-Zip / 属性 / 删除 / 解压等）
	NativeVerb    string // 规范化小写 verb（如 "delete", "rename", "copy", "cut", "paste", "properties"）
	Cancelled     bool
}

const (
	shellMenuNativeCmdFirst = 1000
	shellMenuNativeCmdLast  = 0x7FFF

	coinitApartmentThreaded = 0x2

	cmfNormal        = 0x00000000
	cmfExplore       = 0x00000004
	cmfCanRename     = 0x00000010
	cmfExtendedVerbs = 0x00000100

	gcsVerbW = 0x00000004

	cmicMaskUnicode  = 0x00004000
	cmicMaskPtInvoke = 0x20000000

	mfByCommand  = 0x00000000
	mfByPosition = 0x00000400
	mfString     = 0x00000000
	mfSeparator  = 0x00000800
	mfGrayed     = 0x00000001
	mfDisabled   = 0x00000002
	mfChecked    = 0x00000008

	tpmLeftAlign   = 0x0000
	tpmReturnCmd   = 0x0100
	tpmRightButton = 0x0002

	wsPopup         = 0x80000000
	wsExToolWindow  = 0x00000080
	wmNull          = 0x0000
	wmMeasureItem   = 0x002C
	wmDrawItem      = 0x002B
	wmInitMenuPopup = 0x0117
	wmMenuChar      = 0x0120

	pmRemove           = 0x0001
	qsAllInput         = 0x04FF
	mwmoAlertable      = 0x0002
	mwmoInputAvailable = 0x0004

	swShowNormal = 1
)

var (
	ole32MenuDLL                    = windows.NewLazySystemDLL("ole32.dll")
	user32MenuDLL                   = windows.NewLazySystemDLL("user32.dll")
	procCoInitializeEx              = ole32MenuDLL.NewProc("CoInitializeEx")
	procCoTaskMemFree               = ole32MenuDLL.NewProc("CoTaskMemFree")
	procSHParseDisplayName          = shell32DiskDLL.NewProc("SHParseDisplayName")
	procSHBindToParent              = shell32DiskDLL.NewProc("SHBindToParent")
	procCreatePopupMenu             = user32MenuDLL.NewProc("CreatePopupMenu")
	procDestroyMenu                 = user32MenuDLL.NewProc("DestroyMenu")
	procInsertMenuW                 = user32MenuDLL.NewProc("InsertMenuW")
	procGetMenuItemCount            = user32MenuDLL.NewProc("GetMenuItemCount")
	procGetMenuItemID               = user32MenuDLL.NewProc("GetMenuItemID")
	procEnableMenuItem              = user32MenuDLL.NewProc("EnableMenuItem")
	procTrackPopupMenuEx            = user32MenuDLL.NewProc("TrackPopupMenuEx")
	procGetCursorPos                = user32MenuDLL.NewProc("GetCursorPos")
	procGetForegroundWindow         = user32MenuDLL.NewProc("GetForegroundWindow")
	procGetWindowThreadProcID       = user32MenuDLL.NewProc("GetWindowThreadProcessId")
	procAttachThreadInput           = user32MenuDLL.NewProc("AttachThreadInput")
	procSetForegroundWindow         = user32MenuDLL.NewProc("SetForegroundWindow")
	procMoveWindow                  = user32MenuDLL.NewProc("MoveWindow")
	procPostMessageW                = user32MenuDLL.NewProc("PostMessageW")
	procPeekMessageW                = user32MenuDLL.NewProc("PeekMessageW")
	procTranslateMessage            = user32MenuDLL.NewProc("TranslateMessage")
	procDispatchMessageW            = user32MenuDLL.NewProc("DispatchMessageW")
	procMsgWaitForMultipleObjectsEx = user32MenuDLL.NewProc("MsgWaitForMultipleObjectsEx")
	procRegisterClassExW            = user32MenuDLL.NewProc("RegisterClassExW")
	procCreateWindowExW             = user32MenuDLL.NewProc("CreateWindowExW")
	procDefWindowProcW              = user32MenuDLL.NewProc("DefWindowProcW")
	procGetModuleHandleW            = kernel32DiskDLL.NewProc("GetModuleHandleW")
	procGetCurrentThreadID          = kernel32DiskDLL.NewProc("GetCurrentThreadId")
)

var (
	iidIShellFolder  = windows.GUID{Data1: 0x000214E6, Data2: 0x0000, Data3: 0x0000, Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIContextMenu  = windows.GUID{Data1: 0x000214E4, Data2: 0x0000, Data3: 0x0000, Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIContextMenu2 = windows.GUID{Data1: 0x000214F4, Data2: 0x0000, Data3: 0x0000, Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIContextMenu3 = windows.GUID{Data1: 0xBCFCE0A0, Data2: 0xEC17, Data3: 0x11D0, Data4: [8]byte{0x8D, 0x10, 0x00, 0xA0, 0xC9, 0x0F, 0x27, 0x19}}
)

type winPoint struct {
	X int32
	Y int32
}

type winMsg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      winPoint
}

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type cmInvokeCommandInfoEx struct {
	cbSize        uint32
	fMask         uint32
	hwnd          uintptr
	lpVerb        uintptr
	lpParameters  uintptr
	lpDirectory   uintptr
	nShow         int32
	dwHotKey      uint32
	hIcon         uintptr
	lpTitle       uintptr
	lpVerbW       uintptr
	lpParametersW uintptr
	lpDirectoryW  uintptr
	lpTitleW      uintptr
	ptInvoke      winPoint
}

type comVtbl [32]uintptr

type comObj struct {
	vtbl *comVtbl
}

func (o *comObj) ptr() uintptr {
	return uintptr(unsafe.Pointer(o))
}

func (o *comObj) release() {
	if o == nil || o.vtbl == nil {
		return
	}
	_, _, _ = syscall.SyscallN(o.vtbl[2], o.ptr())
}

func (o *comObj) queryInterface(iid *windows.GUID) (*comObj, bool) {
	if o == nil || o.vtbl == nil {
		return nil, false
	}
	var out *comObj
	hr, _, _ := syscall.SyscallN(o.vtbl[0], o.ptr(), uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out)))
	if int32(hr) >= 0 && out != nil {
		return out, true
	}
	return nil, false
}

type activeShellMenuState struct {
	cm2 *comObj
	cm3 *comObj
}

type shellMenuRequest struct {
	prewarm     bool
	paths       []string
	extended    bool
	protected   bool
	customItems []ShellMenuCustomItem
	reply       chan shellMenuReply
}

type shellMenuReply struct {
	res ShellMenuResult
	err error
}

var (
	shellMenuBusy       atomic.Bool
	shellMenuPrewarmed  atomic.Bool
	shellMenuWorkerOnce sync.Once
	shellMenuQueueMu    sync.Mutex
	shellMenuQueue      []shellMenuRequest
	shellMenuWakeEvent  windows.Handle
	shellMenuHostHWND   atomic.Uintptr
	shellMenuWndMu      sync.RWMutex
	shellMenuWndStates  = map[uintptr]*activeShellMenuState{}
	shellMenuWndProcCB  = syscall.NewCallback(shellMenuHostWndProc)
)

func shellMenuHostWndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	if msg == wmInitMenuPopup || msg == wmDrawItem || msg == wmMeasureItem || msg == wmMenuChar {
		shellMenuWndMu.RLock()
		st := shellMenuWndStates[hwnd]
		shellMenuWndMu.RUnlock()
		if st != nil {
			if st.cm3 != nil && st.cm3.vtbl != nil {
				var res uintptr
				hr, _, _ := syscall.SyscallN(st.cm3.vtbl[7], st.cm3.ptr(), msg, wParam, lParam, uintptr(unsafe.Pointer(&res)))
				if int32(hr) >= 0 {
					if msg == wmMenuChar {
						return res
					}
					return 0
				}
			} else if st.cm2 != nil && st.cm2.vtbl != nil && msg != wmMenuChar {
				hr, _, _ := syscall.SyscallN(st.cm2.vtbl[6], st.cm2.ptr(), msg, wParam, lParam)
				if int32(hr) >= 0 {
					return 0
				}
			}
		}
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return ret
}

func pumpShellMenuMessages() {
	var msg winMsg
	for {
		r, _, _ := procPeekMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, pmRemove)
		if r == 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

func enqueueShellMenuReq(req shellMenuRequest) {
	ensureShellMenuWorker()
	shellMenuQueueMu.Lock()
	shellMenuQueue = append(shellMenuQueue, req)
	ev := shellMenuWakeEvent
	shellMenuQueueMu.Unlock()
	if ev != 0 {
		_ = windows.SetEvent(ev)
	}
}

func popShellMenuReq() (shellMenuRequest, bool) {
	shellMenuQueueMu.Lock()
	defer shellMenuQueueMu.Unlock()
	if len(shellMenuQueue) == 0 {
		return shellMenuRequest{}, false
	}
	req := shellMenuQueue[0]
	shellMenuQueue = shellMenuQueue[1:]
	return req, true
}

// ensureShellMenuWorker 启动唯一常驻 COM STA 专用线程与常驻隐藏宿主窗，
// 空闲期使用 MsgWaitForMultipleObjectsEx + PeekMessageW 运行真正 Win32/COM STA 消息泵，
// 既避免每次冷加载扩展 DLL，也确保发送给宿主窗或 COM 扩展的异步消息永不阻塞超时。
func ensureShellMenuWorker() {
	shellMenuWorkerOnce.Do(func() {
		ev, _ := windows.CreateEvent(nil, 0, 0, nil)
		shellMenuWakeEvent = ev
		ready := make(chan struct{})
		go func() {
			runtime.LockOSThread()
			_, _, _ = procCoInitializeEx.Call(0, coinitApartmentThreaded)

			var hostHwnd uintptr
			namePtr, err := windows.UTF16PtrFromString("AgentDeckNativeShellMenuHost")
			if err == nil {
				hInst, _, _ := procGetModuleHandleW.Call(0)
				wc := wndClassExW{
					cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
					lpfnWndProc:   shellMenuWndProcCB,
					hInstance:     hInst,
					lpszClassName: namePtr,
				}
				_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
				hostHwnd, _, _ = procCreateWindowExW.Call(
					wsExToolWindow,
					uintptr(unsafe.Pointer(namePtr)),
					0,
					wsPopup,
					0, 0, 0, 0,
					0, 0, hInst, 0,
				)
				shellMenuHostHWND.Store(hostHwnd)
			}
			close(ready)

			evHandle := shellMenuWakeEvent
			for {
				pumpShellMenuMessages()
				for {
					req, ok := popShellMenuReq()
					if !ok {
						break
					}
					if req.prewarm {
						prewarmShellExtensionsOnSTA(hostHwnd)
						if req.reply != nil {
							req.reply <- shellMenuReply{}
						}
					} else {
						res, rerr := execShellContextMenuOnSTA(hostHwnd, req.paths, req.extended, req.protected, req.customItems)
						if req.reply != nil {
							req.reply <- shellMenuReply{res: res, err: rerr}
						}
					}
					pumpShellMenuMessages()
				}
				if evHandle != 0 {
					_, _, _ = procMsgWaitForMultipleObjectsEx.Call(
						1,
						uintptr(unsafe.Pointer(&evHandle)),
						0xFFFFFFFF, // INFINITE
						qsAllInput,
						mwmoAlertable|mwmoInputAvailable,
					)
				} else {
					_, _, _ = procMsgWaitForMultipleObjectsEx.Call(0, 0, 50, qsAllInput, mwmoAlertable)
				}
			}
		}()
		<-ready
	})
}

// PrewarmWindowsShellMenu 在进入空间分析模块时后台静默预热 COM STA 套间与本机 Shell 扩展，
// 让用户首次右键菜单也能在数十毫秒内瞬时弹出。
func PrewarmWindowsShellMenu() {
	if !shellMenuPrewarmed.CompareAndSwap(false, true) {
		return
	}
	enqueueShellMenuReq(shellMenuRequest{prewarm: true})
}

func prewarmShellExtensionsOnSTA(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	sysDrive := strings.TrimSpace(os.Getenv("SystemDrive"))
	if sysDrive == "" {
		sysDrive = "C:"
	}
	probeDir := sysDrive + `\Windows`
	if _, err := os.Stat(probeDir); err != nil {
		probeDir = sysDrive + `\`
	}
	_, _ = buildAndQueryShellMenuOnSTA(hwnd, []string{probeDir}, false, true, nil, true)
	if exe, err := os.Executable(); err == nil && exe != "" {
		_, _ = buildAndQueryShellMenuOnSTA(hwnd, []string{exe}, false, false, nil, true)
	}
}

// PathsShareParentDir 判断给定 Windows 路径列表是否全部位于同一父目录（用于判定原生多选支持性）
func PathsShareParentDir(paths []string) bool {
	if len(paths) <= 1 {
		return true
	}
	firstDir := strings.ToLower(filepath.Dir(filepath.Clean(strings.TrimSpace(paths[0]))))
	for _, raw := range paths[1:] {
		clean := filepath.Clean(strings.TrimSpace(raw))
		if clean == "" {
			continue
		}
		if strings.ToLower(filepath.Dir(clean)) != firstDir {
			return false
		}
	}
	return true
}

// ShowWindowsShellContextMenu 在常驻热态 STA 线程弹出完整 Windows 原生 Shell 右键菜单（支持 7-Zip/VS Code/Git/属性/删除等本机扩展，
// 并在菜单顶部无缝置入 AgentDeck 专属命令；严格遵守系统目录防误删保护，跨父目录多选返回 ErrCrossDirectoryShellMenu 绝不静默丢弃）。
func ShowWindowsShellContextMenu(paths []string, extended bool, customItems []ShellMenuCustomItem) (ShellMenuResult, error) {
	return ShowWindowsShellContextMenuWithGuard(paths, extended, false, customItems)
}

// ShowWindowsShellContextMenuWithGuard 支持额外传入外部归属保护标志（如 SafetySystem），双保险禁用并拦截系统菜单删除/剪切/重命名。
func ShowWindowsShellContextMenuWithGuard(paths []string, extended, forceProtected bool, customItems []ShellMenuCustomItem) (ShellMenuResult, error) {
	if len(paths) == 0 {
		return ShellMenuResult{Cancelled: true}, errors.New("no paths provided")
	}
	if !PathsShareParentDir(paths) {
		return ShellMenuResult{Cancelled: true}, ErrCrossDirectoryShellMenu
	}
	if !shellMenuBusy.CompareAndSwap(false, true) {
		return ShellMenuResult{Cancelled: true}, nil
	}
	defer shellMenuBusy.Store(false)

	anyProtected := forceProtected
	if !anyProtected {
		for _, p := range paths {
			if IsProtectedPath(p, false) {
				anyProtected = true
				break
			}
		}
	}

	reply := make(chan shellMenuReply, 1)
	enqueueShellMenuReq(shellMenuRequest{
		paths:       append([]string(nil), paths...),
		extended:    extended,
		protected:   anyProtected,
		customItems: customItems,
		reply:       reply,
	})
	out := <-reply
	return out.res, out.err
}

func execShellContextMenuOnSTA(hwnd uintptr, paths []string, extended, protected bool, customItems []ShellMenuCustomItem) (ShellMenuResult, error) {
	if hwnd == 0 {
		return ShellMenuResult{}, errors.New("shell menu host window unavailable")
	}
	return buildAndQueryShellMenuOnSTA(hwnd, paths, extended, protected, customItems, false)
}

func buildAndQueryShellMenuOnSTA(hwnd uintptr, paths []string, extended, protected bool, customItems []ShellMenuCustomItem, dryRun bool) (ShellMenuResult, error) {
	firstPath := filepath.Clean(strings.TrimSpace(paths[0]))
	if firstPath == "" {
		return ShellMenuResult{Cancelled: true}, errors.New("empty path")
	}
	firstDir := strings.ToLower(filepath.Dir(firstPath))
	sameDirPaths := make([]string, 0, len(paths))
	seen := make(map[string]bool, len(paths))
	for _, raw := range paths {
		clean := filepath.Clean(strings.TrimSpace(raw))
		if clean == "" {
			continue
		}
		key := strings.ToLower(clean)
		if seen[key] {
			continue
		}
		if len(sameDirPaths) > 0 && strings.ToLower(filepath.Dir(clean)) != firstDir {
			return ShellMenuResult{Cancelled: true}, ErrCrossDirectoryShellMenu
		}
		seen[key] = true
		sameDirPaths = append(sameDirPaths, clean)
		if !protected && IsProtectedPath(clean, false) {
			protected = true
		}
	}

	var (
		absPidls     []uintptr
		relPidls     []uintptr
		parentFolder *comObj
	)
	defer func() {
		if parentFolder != nil {
			parentFolder.release()
		}
		for _, pidl := range absPidls {
			if pidl != 0 {
				procCoTaskMemFree.Call(pidl)
			}
		}
	}()

	for i, p := range sameDirPaths {
		u16, err := windows.UTF16PtrFromString(p)
		if err != nil {
			continue
		}
		var absPidl uintptr
		hr, _, _ := procSHParseDisplayName.Call(
			uintptr(unsafe.Pointer(u16)),
			0,
			uintptr(unsafe.Pointer(&absPidl)),
			0,
			0,
		)
		if int32(hr) < 0 || absPidl == 0 {
			continue
		}
		absPidls = append(absPidls, absPidl)

		var (
			folder *comObj
			rel    uintptr
		)
		hrBind, _, _ := procSHBindToParent.Call(
			absPidl,
			uintptr(unsafe.Pointer(&iidIShellFolder)),
			uintptr(unsafe.Pointer(&folder)),
			uintptr(unsafe.Pointer(&rel)),
		)
		if int32(hrBind) < 0 || folder == nil || rel == 0 {
			if folder != nil {
				folder.release()
			}
			continue
		}
		if i == 0 || parentFolder == nil {
			parentFolder = folder
		} else {
			folder.release()
		}
		relPidls = append(relPidls, rel)
	}
	if parentFolder == nil || len(relPidls) == 0 {
		return ShellMenuResult{}, fmt.Errorf("SHBindToParent failed for %s", firstPath)
	}

	var cm1 *comObj
	hrCM, _, _ := syscall.SyscallN(
		parentFolder.vtbl[10], // IShellFolder::GetUIObjectOf
		parentFolder.ptr(),
		hwnd,
		uintptr(len(relPidls)),
		uintptr(unsafe.Pointer(&relPidls[0])),
		uintptr(unsafe.Pointer(&iidIContextMenu)),
		0,
		uintptr(unsafe.Pointer(&cm1)),
	)
	if int32(hrCM) < 0 || cm1 == nil {
		return ShellMenuResult{}, fmt.Errorf("IShellFolder::GetUIObjectOf failed: 0x%08X", uint32(hrCM))
	}
	defer cm1.release()

	cm3, _ := cm1.queryInterface(&iidIContextMenu3)
	if cm3 != nil {
		defer cm3.release()
	}
	cm2, _ := cm1.queryInterface(&iidIContextMenu2)
	if cm2 != nil {
		defer cm2.release()
	}

	shellMenuWndMu.Lock()
	shellMenuWndStates[hwnd] = &activeShellMenuState{cm2: cm2, cm3: cm3}
	shellMenuWndMu.Unlock()
	defer func() {
		shellMenuWndMu.Lock()
		delete(shellMenuWndStates, hwnd)
		shellMenuWndMu.Unlock()
	}()

	hMenu, _, merr := procCreatePopupMenu.Call()
	if hMenu == 0 {
		return ShellMenuResult{}, fmt.Errorf("CreatePopupMenu: %w", merr)
	}
	defer procDestroyMenu.Call(hMenu)

	// 1. 顶部置入 AgentDeck 专属动作
	pos := uintptr(0)
	insertedAnyCustom := false
	for _, it := range customItems {
		if it.ID == 0 || it.ID >= shellMenuNativeCmdFirst || strings.TrimSpace(it.Label) == "" {
			continue
		}
		lblPtr, lerr := windows.UTF16PtrFromString(it.Label)
		if lerr != nil {
			continue
		}
		flags := uintptr(mfByPosition | mfString)
		if it.Disabled {
			flags |= mfGrayed
		}
		if it.Checked {
			flags |= mfChecked
		}
		procInsertMenuW.Call(hMenu, pos, flags, uintptr(it.ID), uintptr(unsafe.Pointer(lblPtr)))
		pos++
		insertedAnyCustom = true
		if it.SeparatorAfter {
			procInsertMenuW.Call(hMenu, pos, mfByPosition|mfSeparator, 0, 0)
			pos++
		}
	}
	if insertedAnyCustom && (len(customItems) == 0 || !customItems[len(customItems)-1].SeparatorAfter) {
		procInsertMenuW.Call(hMenu, pos, mfByPosition|mfSeparator, 0, 0)
		pos++
	}

	// 2. 追加完整 Windows 原生 Shell 右键菜单项
	cmf := uintptr(cmfNormal | cmfExplore)
	if len(sameDirPaths) == 1 && !protected {
		cmf |= cmfCanRename
	}
	if extended {
		cmf |= cmfExtendedVerbs
	}
	hrQ, _, _ := syscall.SyscallN(
		cm1.vtbl[3], // IContextMenu::QueryContextMenu
		cm1.ptr(),
		hMenu,
		pos,
		shellMenuNativeCmdFirst,
		shellMenuNativeCmdLast,
		cmf,
	)
	if int32(hrQ) < 0 {
		return ShellMenuResult{}, fmt.Errorf("IContextMenu::QueryContextMenu failed: 0x%08X", uint32(hrQ))
	}
	// 受系统保护的目标：直接在原生菜单中灰掉删除/剪切/重命名等破坏性命令
	if protected && !dryRun {
		disableProtectedNativeMenuItems(hMenu, cm1)
	}
	if dryRun {
		return ShellMenuResult{Cancelled: true}, nil
	}

	// 3. 瞬时交接焦点至常驻宿主窗并在鼠标当前坐标弹出菜单
	var pt winPoint
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	procMoveWindow.Call(hwnd, uintptr(pt.X), uintptr(pt.Y), 0, 0, 0)

	fgHwnd, _, _ := procGetForegroundWindow.Call()
	curTid, _, _ := procGetCurrentThreadID.Call()
	var fgTid uintptr
	if fgHwnd != 0 {
		fgTid, _, _ = procGetWindowThreadProcID.Call(fgHwnd, 0)
	}
	attached := false
	if fgTid != 0 && fgTid != curTid {
		if r, _, _ := procAttachThreadInput.Call(curTid, fgTid, 1); r != 0 {
			attached = true
		}
	}
	procSetForegroundWindow.Call(hwnd)
	if attached {
		procAttachThreadInput.Call(curTid, fgTid, 0)
	}

	chosen, _, _ := procTrackPopupMenuEx.Call(
		hMenu,
		tpmReturnCmd|tpmRightButton|tpmLeftAlign,
		uintptr(pt.X),
		uintptr(pt.Y),
		hwnd,
		0,
	)
	procPostMessageW.Call(hwnd, wmNull, 0, 0)

	if chosen == 0 {
		return ShellMenuResult{Cancelled: true}, nil
	}
	if chosen < shellMenuNativeCmdFirst {
		return ShellMenuResult{CustomID: uint32(chosen)}, nil
	}

	// 4. 解析原生命令规范 verb 并做硬保护二次拦截（绝不允许通过系统菜单绕过系统目录保护）
	cmdOffset := chosen - shellMenuNativeCmdFirst
	verb := queryShellMenuVerb(cm1, cmdOffset)
	if protected && isDestructiveShellVerb(verb) {
		return ShellMenuResult{
			InvokedNative: false,
			NativeVerb:    verb,
		}, ErrProtectedSystemPath
	}
	if verb == "rename" && len(sameDirPaths) == 1 {
		return ShellMenuResult{
			InvokedNative: false,
			NativeVerb:    "rename",
		}, nil
	}

	ici := cmInvokeCommandInfoEx{
		cbSize:   uint32(unsafe.Sizeof(cmInvokeCommandInfoEx{})),
		fMask:    cmicMaskUnicode | cmicMaskPtInvoke,
		hwnd:     hwnd,
		lpVerb:   cmdOffset,
		lpVerbW:  cmdOffset,
		nShow:    swShowNormal,
		ptInvoke: pt,
	}
	hrInv, _, _ := syscall.SyscallN(
		cm1.vtbl[4], // IContextMenu::InvokeCommand
		cm1.ptr(),
		uintptr(unsafe.Pointer(&ici)),
	)
	if int32(hrInv) < 0 {
		if uint32(hrInv) == 0x800704C7 {
			return ShellMenuResult{Cancelled: true, NativeVerb: verb}, nil
		}
		return ShellMenuResult{NativeVerb: verb}, fmt.Errorf("IContextMenu::InvokeCommand failed: 0x%08X", uint32(hrInv))
	}
	return ShellMenuResult{
		InvokedNative: true,
		NativeVerb:    verb,
	}, nil
}

func disableProtectedNativeMenuItems(hMenu uintptr, cm1 *comObj) {
	cntR, _, _ := procGetMenuItemCount.Call(hMenu)
	cnt := int(int32(cntR))
	for i := 0; i < cnt; i++ {
		idR, _, _ := procGetMenuItemID.Call(hMenu, uintptr(i))
		id := uint32(idR)
		if id == 0xFFFFFFFF || id < shellMenuNativeCmdFirst || id > shellMenuNativeCmdLast {
			continue
		}
		verb := queryShellMenuVerb(cm1, uintptr(id-shellMenuNativeCmdFirst))
		if isDestructiveShellVerb(verb) {
			procEnableMenuItem.Call(hMenu, uintptr(id), mfByCommand|mfGrayed|mfDisabled)
		}
	}
}

func isDestructiveShellVerb(verb string) bool {
	switch strings.ToLower(strings.TrimSpace(verb)) {
	case "delete", "cut", "rename", "shred", "wipe", "erase", "uninstall":
		return true
	default:
		return false
	}
}

func queryShellMenuVerb(cm1 *comObj, cmdOffset uintptr) string {
	var buf [128]uint16
	hr, _, _ := syscall.SyscallN(
		cm1.vtbl[5], // IContextMenu::GetCommandString
		cm1.ptr(),
		cmdOffset,
		gcsVerbW,
		0,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
	)
	if int32(hr) < 0 {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(windows.UTF16ToString(buf[:])))
}
