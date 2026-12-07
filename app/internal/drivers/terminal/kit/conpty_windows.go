//go:build windows

package termkit

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	conptyPipeBufferBytes            = 128 * 1024
	procThreadAttributePseudoConsole = 0x00020016
	// pseudoConsoleGlyphWidthGraphemes 对应微软 ConPTY 的 PSEUDOCONSOLE_GLYPH_WIDTH_GRAPHEMES (0x08)，
	// 按 Unicode Grapheme Cluster 计算宽字符/Emoji 宽度，与 libghostty-vt ModeGraphemes (2027) 严格对齐。
	pseudoConsoleGlyphWidthGraphemes = 0x08
)

type conptyProc interface {
	Call(a ...uintptr) (r1, r2 uintptr, lastErr error)
}

type conptyBackend struct {
	dllPath  string
	modern   bool
	createPC conptyProc
	resizePC conptyProc
	clearPC  conptyProc
	closePC  conptyProc
	initErr  error
}

var (
	conptyBackendOnce sync.Once
	activeBackend     conptyBackend
)

// ConPTY 封装 Windows 伪控制台会话，优先加载现代微软官方 conpty.dll + OpenConsole.exe
// （完整透传 Bracketed Paste \x1b[200~...\x1b[201~ 与现代 VT 交互，消除 Win10 旧版 conhost.exe 的
// 粘贴“打字机效果”与 WSL codex Ctrl+C 失效问题），缺失时自动无缝回退至系统 kernel32.dll。
type ConPTY struct {
	mu        sync.Mutex
	closeOnce sync.Once
	backend   conptyBackend
	hPC       uintptr
	inW       *os.File
	outR      *os.File
	closed    bool
}

// ConPTYBackendInfo 返回当前进程已激活的 ConPTY 后端信息（供日志诊断与回归测试校验）。
func ConPTYBackendInfo() (dllPath string, modern bool, err error) {
	b := resolveConPTYBackend()
	return b.dllPath, b.modern, b.initErr
}

func resolveConPTYBackend() conptyBackend {
	conptyBackendOnce.Do(func() {
		activeBackend = initConPTYBackend()
	})
	return activeBackend
}

func initConPTYBackend() conptyBackend {
	override := strings.TrimSpace(os.Getenv("AGENT_DECK_CONPTY_DIR"))
	if strings.EqualFold(override, "system") || strings.EqualFold(override, "kernel32") {
		return initKernel32Backend()
	}
	if override != "" {
		if b, ok := tryLoadConPTYDir(override, false); ok {
			return b
		}
	}

	// 1. 优先从应用自有原生库目录加载（随安装包/便携版及开发态 app/lib/conpty 分发）
	for _, dir := range appConPTYCandidateDirs() {
		if b, ok := tryLoadConPTYDir(dir, false); ok {
			return b
		}
	}

	// 2. 兜底复用本机已安装且通过微软 Authenticode 签名校验的官方 ConPTY 组件
	for _, dir := range trustedLocalConPTYDirs() {
		if b, ok := tryLoadConPTYDir(dir, true); ok {
			return b
		}
	}

	// 3. 最终回退至系统自带 kernel32.dll
	return initKernel32Backend()
}

func initKernel32Backend() conptyBackend {
	dll := windows.NewLazySystemDLL("kernel32.dll")
	createPC := dll.NewProc("CreatePseudoConsole")
	resizePC := dll.NewProc("ResizePseudoConsole")
	closePC := dll.NewProc("ClosePseudoConsole")
	if err := createPC.Find(); err != nil {
		return conptyBackend{initErr: errors.New("conpty: CreatePseudoConsole requires Windows 10 1809 or later")}
	}
	if err := resizePC.Find(); err != nil {
		return conptyBackend{initErr: err}
	}
	if err := closePC.Find(); err != nil {
		return conptyBackend{initErr: err}
	}
	build := windows.RtlGetVersion().BuildNumber
	return conptyBackend{
		dllPath:  "kernel32.dll",
		modern:   build >= 26100,
		createPC: createPC,
		resizePC: resizePC,
		closePC:  closePC,
	}
}

func tryLoadConPTYDir(dir string, verifySignature bool) (conptyBackend, bool) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return conptyBackend{}, false
	}
	dllPath := filepath.Join(dir, "conpty.dll")
	hostPath := filepath.Join(dir, "OpenConsole.exe")
	if !isRegularFile(dllPath) || !isRegularFile(hostPath) {
		return conptyBackend{}, false
	}
	if verifySignature {
		if !verifyAuthenticodeTrust(dllPath) || !verifyAuthenticodeTrust(hostPath) {
			return conptyBackend{}, false
		}
	}
	// 全局常驻加载一次，不在单会话关闭时卸载 DLL，防止并发会话竞态释放。
	dll, err := windows.LoadDLL(dllPath)
	if err != nil {
		return conptyBackend{}, false
	}
	createPC, err := dll.FindProc("CreatePseudoConsole")
	if err != nil {
		_ = dll.Release()
		return conptyBackend{}, false
	}
	resizePC, err := dll.FindProc("ResizePseudoConsole")
	if err != nil {
		_ = dll.Release()
		return conptyBackend{}, false
	}
	closePC, err := dll.FindProc("ClosePseudoConsole")
	if err != nil {
		_ = dll.Release()
		return conptyBackend{}, false
	}
	clearPC, _ := dll.FindProc("ClearPseudoConsole")
	if clearPC == nil {
		clearPC, _ = dll.FindProc("ConptyClearPseudoConsole")
	}
	return conptyBackend{
		dllPath:  dllPath,
		modern:   true,
		createPC: createPC,
		resizePC: resizePC,
		clearPC:  clearPC,
		closePC:  closePC,
	}, true
}

func appConPTYCandidateDirs() []string {
	seen := make(map[string]struct{}, 16)
	var out []string
	add := func(dir string) {
		clean := filepath.Clean(strings.TrimSpace(dir))
		if clean == "" || clean == "." {
			return
		}
		key := strings.ToLower(clean)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, clean)
	}
	addRoots := func(start string) {
		cur := filepath.Clean(strings.TrimSpace(start))
		if cur == "" {
			return
		}
		add(filepath.Join(cur, "lib", "conpty"))
		add(filepath.Join(cur, "conpty"))
		add(filepath.Join(cur, "lib"))
		for i := 0; i < 6; i++ {
			add(filepath.Join(cur, "lib", "conpty"))
			add(filepath.Join(cur, "app", "lib", "conpty"))
			parent := filepath.Dir(cur)
			if parent == cur {
				break
			}
			cur = parent
		}
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		addRoots(filepath.Dir(exe))
	}
	if wd, err := os.Getwd(); err == nil && wd != "" {
		addRoots(wd)
	}
	return out
}

func trustedLocalConPTYDirs() []string {
	var bases []string
	if localApp := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localApp != "" {
		prog := filepath.Join(localApp, "Programs")
		bases = append(bases,
			filepath.Join(prog, "Microsoft VS Code"),
			filepath.Join(prog, "Microsoft VS Code Insiders"),
			filepath.Join(prog, "cursor"),
			filepath.Join(prog, "Kiro"),
			filepath.Join(prog, "Windsurf"),
		)
	}
	if progFiles := strings.TrimSpace(os.Getenv("ProgramFiles")); progFiles != "" {
		bases = append(bases,
			filepath.Join(progFiles, "Microsoft VS Code"),
			filepath.Join(progFiles, "Microsoft VS Code Insiders"),
		)
	}

	rel := filepath.Join("resources", "app", "node_modules.asar.unpacked", "node-pty", "build", "Release", "conpty")
	var out []string
	seen := make(map[string]struct{}, 8)
	add := func(p string) {
		clean := filepath.Clean(p)
		key := strings.ToLower(clean)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, clean)
	}
	for _, base := range bases {
		if info, err := os.Stat(base); err != nil || !info.IsDir() {
			continue
		}
		// 直接布局（如 Kiro / Cursor / 旧版 VS Code）
		direct := filepath.Join(base, rel)
		if isRegularFile(filepath.Join(direct, "conpty.dll")) {
			add(direct)
		}
		// 版本哈希子目录布局（新版 VS Code：<base>/<commit>/resources/app/...）
		entries, err := os.ReadDir(base)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			cand := filepath.Join(base, e.Name(), rel)
			if isRegularFile(filepath.Join(cand, "conpty.dll")) {
				add(cand)
			}
		}
	}
	return out
}

func isRegularFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

var (
	kernel32ConPTYDLL           = windows.NewLazySystemDLL("kernel32.dll")
	procUpdateProcThreadAttr    = kernel32ConPTYDLL.NewProc("UpdateProcThreadAttribute")
	wintrustDLL                 = windows.NewLazySystemDLL("wintrust.dll")
	procWinVerifyTrust          = wintrustDLL.NewProc("WinVerifyTrust")
)

type winTrustFileInfo struct {
	cbStruct      uint32
	pcwszFilePath *uint16
	hFile         windows.Handle
	pgKnownSubject *windows.GUID
}

type winTrustData struct {
	cbStruct            uint32
	pPolicyCallbackData uintptr
	pSIPClientData      uintptr
	dwUIChoice          uint32
	fdwRevocationChecks uint32
	dwUnionChoice       uint32
	pFile               *winTrustFileInfo
	dwStateAction       uint32
	hWVTStateData       windows.Handle
	pwszURLReference    *uint16
	dwProvFlags         uint32
	dwUIContext         uint32
	pSignatureSettings  uintptr
}

var winTrustActionGenericVerifyV2 = windows.GUID{
	Data1: 0x00AAC56B,
	Data2: 0xCD44,
	Data3: 0x11D0,
	Data4: [8]byte{0x8C, 0xC2, 0x00, 0xC0, 0x4F, 0xC2, 0x95, 0xEE},
}

// verifyAuthenticodeTrust 离线校验 PE 文件是否具备受信任的 Authenticode 数字签名，绝不触发网络请求。
func verifyAuthenticodeTrust(filePath string) bool {
	if err := procWinVerifyTrust.Find(); err != nil {
		return false
	}
	pathPtr, err := windows.UTF16PtrFromString(filePath)
	if err != nil {
		return false
	}
	const (
		wtdUINone                  = 2
		wtdRevocationCheckNone     = 0
		wtdChoiceFile              = 1
		wtdStateActionVerify       = 1
		wtdStateActionClose        = 2
		wtdCacheOnlyURLRetrieval   = 0x00001000
		wtdRevocationCheckNoneFlag = 0x00000010
	)
	fi := winTrustFileInfo{
		cbStruct:      uint32(unsafe.Sizeof(winTrustFileInfo{})),
		pcwszFilePath: pathPtr,
	}
	td := winTrustData{
		cbStruct:            uint32(unsafe.Sizeof(winTrustData{})),
		dwUIChoice:          wtdUINone,
		fdwRevocationChecks: wtdRevocationCheckNone,
		dwUnionChoice:       wtdChoiceFile,
		pFile:               &fi,
		dwStateAction:       wtdStateActionVerify,
		dwProvFlags:         wtdCacheOnlyURLRetrieval | wtdRevocationCheckNoneFlag,
	}
	action := winTrustActionGenericVerifyV2
	r, _, _ := procWinVerifyTrust.Call(
		uintptr(windows.InvalidHandle),
		uintptr(unsafe.Pointer(&action)),
		uintptr(unsafe.Pointer(&td)),
	)
	td.dwStateAction = wtdStateActionClose
	_, _, _ = procWinVerifyTrust.Call(
		uintptr(windows.InvalidHandle),
		uintptr(unsafe.Pointer(&action)),
		uintptr(unsafe.Pointer(&td)),
	)
	return r == 0
}

// OpenConPTY 创建指定行列尺寸的 Windows ConPTY 实例（默认 128 KiB 双向管道缓冲）。
func OpenConPTY(cols, rows int) (*ConPTY, error) {
	b := resolveConPTYBackend()
	if b.initErr != nil {
		return nil, b.initErr
	}
	var inR, inW, outR, outW windows.Handle
	if err := windows.CreatePipe(&inR, &inW, nil, conptyPipeBufferBytes); err != nil {
		return nil, fmt.Errorf("conpty: create input pipe: %w", err)
	}
	if err := windows.CreatePipe(&outR, &outW, nil, conptyPipeBufferBytes); err != nil {
		_ = windows.CloseHandle(inR)
		_ = windows.CloseHandle(inW)
		return nil, fmt.Errorf("conpty: create output pipe: %w", err)
	}

	var hPC uintptr
	coord := packConPTYCoord(cols, rows)
	flags := uintptr(0)
	if b.modern && b.dllPath != "kernel32.dll" {
		flags = pseudoConsoleGlyphWidthGraphemes
	}
	r, _, _ := b.createPC.Call(
		coord,
		uintptr(inR),
		uintptr(outW),
		flags,
		uintptr(unsafe.Pointer(&hPC)),
	)
	if r != 0 && flags != 0 {
		// 较老版本的自带/第三方受信任 conpty.dll 可能不支持 0x08 标志，保留管道句柄并立即回退 dwFlags=0 重试。
		hPC = 0
		r, _, _ = b.createPC.Call(
			coord,
			uintptr(inR),
			uintptr(outW),
			0,
			uintptr(unsafe.Pointer(&hPC)),
		)
	}
	// ConPTY 已复制并接管子端句柄，立即关闭本进程侧副本。
	_ = windows.CloseHandle(inR)
	_ = windows.CloseHandle(outW)
	if r != 0 {
		_ = windows.CloseHandle(inW)
		_ = windows.CloseHandle(outR)
		return nil, fmt.Errorf("conpty: CreatePseudoConsole failed: 0x%x", r)
	}
	return &ConPTY{
		backend: b,
		hPC:     hPC,
		inW:     os.NewFile(uintptr(inW), "conpty-in"),
		outR:    os.NewFile(uintptr(outR), "conpty-out"),
	}, nil
}

// IsModern 返回当前会话是否运行在支持现代 VT 透传（含 Bracketed Paste）的 ConPTY 后端。
func (c *ConPTY) IsModern() bool {
	if c == nil {
		return false
	}
	return c.backend.modern
}

// Spawn 在当前 ConPTY 中启动子进程，返回其 PID 与进程句柄（调用方负责 CloseHandle）。
func (c *ConPTY) Spawn(program string, args []string, dir string, env []string) (int, windows.Handle, error) {
	c.mu.Lock()
	hPC := c.hPC
	closed := c.closed
	c.mu.Unlock()
	if closed || hPC == 0 {
		return 0, 0, errors.New("conpty: closed")
	}

	attrList, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return 0, 0, fmt.Errorf("conpty: init proc thread attr list: %w", err)
	}
	defer attrList.Delete()
	if r, _, callErr := procUpdateProcThreadAttr.Call(
		uintptr(unsafe.Pointer(attrList.List())),
		0,
		procThreadAttributePseudoConsole,
		hPC,
		unsafe.Sizeof(hPC),
		0,
		0,
	); r == 0 {
		return 0, 0, fmt.Errorf("conpty: update pseudo console attr: %w", callErr)
	}

	var si windows.StartupInfoEx
	si.Cb = uint32(unsafe.Sizeof(si))
	si.ProcThreadAttributeList = attrList.List()
	si.Flags = windows.STARTF_USESTDHANDLES
	si.StdInput = windows.InvalidHandle
	si.StdOutput = windows.InvalidHandle
	si.StdErr = windows.InvalidHandle

	var appPtr *uint16
	if strings.TrimSpace(program) != "" {
		appPtr, err = windows.UTF16PtrFromString(program)
		if err != nil {
			return 0, 0, err
		}
	}
	cmdArgs := args
	if len(cmdArgs) == 0 && program != "" {
		cmdArgs = []string{program}
	}
	cmdPtr, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(cmdArgs))
	if err != nil {
		return 0, 0, err
	}

	var dirPtr *uint16
	if strings.TrimSpace(dir) != "" {
		dirPtr, err = windows.UTF16PtrFromString(dir)
		if err != nil {
			return 0, 0, err
		}
	}

	var envPtr *uint16
	var envBlock []uint16
	if len(env) > 0 {
		envBlock = buildWindowsEnvBlock(env)
		if len(envBlock) > 0 {
			envPtr = &envBlock[0]
		}
	}

	EnsureConsoleCtrlCEnabled()
	var pi windows.ProcessInformation
	flags := uint32(windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_UNICODE_ENVIRONMENT)
	if err := windows.CreateProcess(appPtr, cmdPtr, nil, nil, false, flags, envPtr, dirPtr, &si.StartupInfo, &pi); err != nil {
		return 0, 0, err
	}
	_ = windows.CloseHandle(pi.Thread)
	return int(pi.ProcessId), pi.Process, nil
}

// Read 从 ConPTY 输出流读取字节。
func (c *ConPTY) Read(b []byte) (int, error) {
	if c == nil || c.outR == nil {
		return 0, errors.New("conpty: closed")
	}
	return c.outR.Read(b)
}

// Write 将字节连续零延时写入 ConPTY 输入流。
func (c *ConPTY) Write(b []byte) (int, error) {
	if c == nil || c.inW == nil {
		return 0, errors.New("conpty: closed")
	}
	return WriteAllChunked(c.inW, b, DefaultPTYWriteChunkBytes)
}

// Resize 调整伪控制台行列尺寸。
func (c *ConPTY) Resize(cols, rows int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.hPC == 0 {
		return nil
	}
	r, _, _ := c.backend.resizePC.Call(c.hPC, packConPTYCoord(cols, rows))
	if r != 0 {
		return fmt.Errorf("conpty: ResizePseudoConsole failed: 0x%x", r)
	}
	return nil
}

// ClearConsole 通知宿主伪控制台同步清屏并保留光标所在行在顶部，避免下一帧复原旧行。
func (c *ConPTY) ClearConsole() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.hPC == 0 {
		return nil
	}
	if c.backend.clearPC != nil {
		r, _, _ := c.backend.clearPC.Call(c.hPC, 1)
		if r != 0 {
			return fmt.Errorf("conpty: ClearPseudoConsole failed: 0x%x", r)
		}
		return nil
	}
	if windows.RtlGetVersion().BuildNumber < 26100 {
		return nil
	}
	signals := **(**windows.Handle)(unsafe.Pointer(&c.hPC))
	var written uint32
	return windows.WriteFile(signals, []byte{2, 0}, &written, nil)
}

// Close 幂等关闭伪控制台；异步调用 ClosePseudoConsole 以避免在输出管道排空前死锁。
func (c *ConPTY) Close() error {
	if c == nil {
		return nil
	}
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		hPC := c.hPC
		c.hPC = 0
		inW := c.inW
		outR := c.outR
		closePC := c.backend.closePC
		c.mu.Unlock()

		if inW != nil {
			_ = inW.Close()
		}
		go func() {
			if hPC != 0 && closePC != nil {
				_, _, _ = closePC.Call(hPC)
			}
			if outR != nil {
				_ = outR.Close()
			}
		}()
	})
	return nil
}

func packConPTYCoord(cols, rows int) uintptr {
	c := uint16(max(1, min(cols, 0x7FFF)))
	r := uint16(max(1, min(rows, 0x7FFF)))
	return uintptr(c) | uintptr(r)<<16
}

// buildWindowsEnvBlock 对 Windows 环境变量按大小写不敏感键去重（后者覆盖前者）并编码为双 NUL 结尾 UTF-16 块。
func buildWindowsEnvBlock(env []string) []uint16 {
	dedup := make(map[string]string, len(env))
	for _, kv := range env {
		idx := strings.IndexByte(kv, '=')
		if idx <= 0 {
			continue
		}
		key := strings.ToUpper(kv[:idx])
		dedup[key] = kv
	}
	keys := make([]string, 0, len(dedup))
	for k := range dedup {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var block []uint16
	for _, k := range keys {
		kv := dedup[k]
		if strings.IndexByte(kv, 0) >= 0 {
			continue
		}
		block = append(block, utf16.Encode([]rune(kv))...)
		block = append(block, 0)
	}
	if len(block) == 0 {
		block = append(block, 0)
	}
	return append(block, 0)
}
