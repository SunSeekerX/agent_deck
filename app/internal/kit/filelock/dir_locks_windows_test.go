//go:build windows

package filelock

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestDirLockPathAndIDEWindowMatchingRules(t *testing.T) {
	t.Parallel()

	norm := normalizeWinDirPrefix(`D:\Code\api\`)
	if norm != `d:\code\api` {
		t.Fatalf("normalizeWinDirPrefix got %q", norm)
	}
	if stripWinExtendedPrefix(`\\?\UNC\wsl.localhost\Ubuntu\home\ssx\app`) != `\\wsl.localhost\Ubuntu\home\ssx\app` {
		t.Fatal("stripWinExtendedPrefix failed to restore \\\\?\\UNC\\ prefix")
	}

	// 1. CommandLine 边界校验：严格按参数切分，严禁在引号内空格处把 "D:\Code\api backup\server.js" 误判为 "D:\Code\api"（#10）
	positiveCmds := []string{
		`"C:\Program Files\nodejs\node.exe" "D:\Code\api\scripts\dev.js"`,
		`code.exe --type=utility --folder-uri="file:///d%3A/code/api"`,
		`gopls.exe serve D:/Code/api`,
		`java.exe -cp "C:\libs\a.jar;D:\Code\api\bin" Main`,
	}
	for _, cmd := range positiveCmds {
		if !commandLineReferencesDirWin(cmd, norm) {
			t.Errorf("expected commandLineReferencesDirWin true for %q", cmd)
		}
	}
	negativeCmds := []string{
		`"C:\Program Files\nodejs\node.exe" "D:\Code\api_v2\scripts\dev.js"`,
		`"C:\Program Files\nodejs\node.exe" "D:\Code\api backup\server.js"`,
		`node.exe --watch="D:\Code\api copy\index.js"`,
		`code.exe --type=utility --folder-uri="file:///d%3A/code/api%20backup"`,
		`code.exe --folder-uri="file:///d%3A/code/api_other"`,
	}
	for _, cmd := range negativeCmds {
		if commandLineReferencesDirWin(cmd, norm) {
			t.Errorf("expected commandLineReferencesDirWin false for sibling/space path %q", cmd)
		}
	}

	// 2. 根多窗口 Code.exe 无 --type= 时不单凭启动参数判定
	if shouldTrustCommandLineDirMatch("Code.exe", `"C:\Users\u\AppData\Local\Programs\Microsoft VS Code\Code.exe" "D:\Code\api"`) {
		t.Fatal("root multi-window Code.exe must rely on open handles, not stale startup argv")
	}
	if !shouldTrustCommandLineDirMatch("Code.exe", `Code.exe --type=utility --folder-uri=file:///d:/code/api`) {
		t.Fatal("Code.exe child utility process with --type= should allow command line matching")
	}

	// 3. VS Code / JetBrains 窗口标题匹配：仅匹配项目根段，绝不匹配打开文件名，且绝不跨本地/WSL 混配（#2）
	if _, seg := matchIDEWindowToTargetDir("● main.go - api - Visual Studio Code", `D:\Code\api`, norm, "Code.exe"); !seg {
		t.Fatal("expected dirty file VS Code title to match root segment api")
	}
	if full, seg := matchIDEWindowToTargetDir("api - other_project - Visual Studio Code", `D:\Code\api`, norm, "Code.exe"); full || seg {
		t.Fatal("editor filename 'api' inside other_project must NEVER match project folder api")
	}
	if full, seg := matchIDEWindowToTargetDir("api [WSL: Ubuntu] - Visual Studio Code", `D:\Code\api`, norm, "Code.exe"); full || seg {
		t.Fatal("Remote-WSL window title must NEVER match local Windows project folder")
	}
	wslClean := `\\wsl.localhost\Ubuntu\home\ssx\api`
	if _, seg := matchIDEWindowToTargetDir("index.ts - api [WSL: Ubuntu] - Visual Studio Code", wslClean, normalizeWinDirPrefix(wslClean), "Code.exe"); !seg {
		t.Fatal("expected Remote-WSL window title to match exact WSL distro project folder")
	}
	if full, _ := matchIDEWindowToTargetDir(`api [D:\Code\api] – main.go – GoLand`, `D:\Code\api`, norm, "goland64.exe"); !full {
		t.Fatal("expected GoLand title with full path bracket to match fullPathMatch")
	}

	// 4. 无实际文件/句柄证据时 enrichAndMatchIDEProjectWindows 绝不可凭窗口标题伪造占用项（#2）
	emptySeen := map[uint32]LockerProcess{}
	enrichAndMatchIDEProjectWindows(`D:\Code\api`, norm, map[uint32]procSnapshotItem{}, emptySeen, nil)
	if len(emptySeen) != 0 {
		t.Fatalf("enrichAndMatchIDEProjectWindows must not synthesize lockers without real lock evidence, got %+v", emptySeen)
	}

	// 5. 检测到同 IDE 树内存在同名其他路径（如 D:\personal\api 与 D:\company\api）时，强制标记 ManualCloseOnly=true
	if !commandLineReferencesSameBaseOtherDirWin(`Code.exe --type=extensionHost --folder-uri=file:///d%3A/personal/api`, `d:\company\api`, "api") {
		t.Fatal("expected sibling same-basename folder-uri to be flagged as conflict")
	}
}

func TestMultiWindowIDENeverForceKillsSharedProcessAndVerifiesWindowOwnership(t *testing.T) {
	t.Parallel()

	// 启动一个真实的后台受控进程模拟多窗口共享宿主或拒绝 WM_CLOSE 的窗口宿主
	cmd := exec.Command("cmd.exe", "/c", "ping -n 30 127.0.0.1 >nul")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start dummy host: %v", err)
	}
	pid := uint32(cmd.Process.Pid)
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	})
	time.Sleep(80 * time.Millisecond)
	startTime := queryProcessStartTime(pid)
	if startTime == 0 {
		t.Fatal("expected non-zero process StartTime")
	}

	// 1. StartTime == 0 必须拒绝强杀（防 PID 复用漏洞 #6）
	resZeroStart := TerminateLockers([]LockerProcess{{
		PID:       pid,
		StartTime: 0,
		Name:      "cmd.exe",
	}}, true)
	if len(resZeroStart) != 1 || resZeroStart[0].Success || !processExists(pid) {
		t.Fatalf("StartTime==0 must be rejected without killing process, res=%+v alive=%v", resZeroStart, processExists(pid))
	}

	// 2. 多窗口 IDE 进程（如 Code.exe）即使传入 force=true 且无窗口句柄，也绝不可执行 TerminateProcess（#1）
	resIDE := TerminateLockers([]LockerProcess{{
		PID:       pid,
		StartTime: startTime,
		Name:      "Code.exe",
		AppName:   "Visual Studio Code",
	}}, true)
	if len(resIDE) != 1 || resIDE[0].Success || !processExists(pid) {
		t.Fatalf("multi-window Code.exe without verified window must never be force-killed, res=%+v alive=%v", resIDE, processExists(pid))
	}

	// 3. 在当前测试进程内创建一个忽略 WM_CLOSE 的真实 Win32 窗口（PID 为自身，故意绑定到子进程 PID 测试 HWND 归属不匹配拦截 #11）
	hwndReady := make(chan uintptr, 1)
	stopWin := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		clsName, _ := windows.UTF16PtrFromString("STATIC")
		winTitle, _ := windows.UTF16PtrFromString("main.go - api - Visual Studio Code")
		procCreateWin := modUser32.NewProc("CreateWindowExW")
		procDestroyWin := modUser32.NewProc("DestroyWindow")
		hwnd, _, _ := procCreateWin.Call(
			0,
			uintptr(unsafe.Pointer(clsName)),
			uintptr(unsafe.Pointer(winTitle)),
			0,
			0, 0, 100, 100,
			0, 0, 0, 0,
		)
		hwndReady <- hwnd
		<-stopWin
		if hwnd != 0 {
			_, _, _ = procDestroyWin.Call(hwnd)
		}
	}()
	fakeHWND := <-hwndReady
	t.Cleanup(func() { close(stopWin) })

	if fakeHWND != 0 {
		// HWND 属于当前测试进程而非 pid，verifyWindowMatchesProcessAndProject 必须拦截且绝不强杀 pid（#1、#11）
		resMismatchHWND := TerminateLockers([]LockerProcess{{
			PID:             pid,
			StartTime:       startTime,
			Name:            "Code.exe",
			WindowHandle:    fakeHWND,
			WindowTitle:     "main.go - api - Visual Studio Code",
			WindowCloseOnly: true,
		}}, true)
		if len(resMismatchHWND) != 1 || resMismatchHWND[0].Success || !processExists(pid) {
			t.Fatalf("mismatched HWND PID must be rejected and never escalate to TerminateProcess, res=%+v", resMismatchHWND)
		}
	}
}

func TestInspectDirLocksAndTerminatePreservesUnrelatedChildProcess(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	projA := filepath.Join(base, "project_a")
	projB := filepath.Join(base, "project_b")
	for _, d := range []string{projA, projB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// 启动父进程 shell 位于 projA，并在其下派生一个工作目录位于 projB 的独立后台子进程（模拟在 A 的终端启动 B 的后台服务 #6）
	// 注意使用 SysProcAttr.CmdLine 避免 Go 标准库将引号转义为 \" 导致 cmd.exe 内置 start 解析失败。
	parentCmd := exec.Command("cmd.exe")
	parentCmd.Dir = projA
	parentCmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow: true,
		CmdLine:    `cmd.exe /c "start "" /B /D "` + projB + `" ping.exe -n 30 127.0.0.1 && ping.exe -n 30 127.0.0.1 >nul"`,
	}
	if err := parentCmd.Start(); err != nil {
		t.Fatalf("start parent cmd: %v", err)
	}
	parentPID := uint32(parentCmd.Process.Pid)

	time.Sleep(260 * time.Millisecond)

	// 找到 projB 下的 ping.exe 子进程 PID，确保测试结束时精确回收不残留
	_, procs, _ := snapshotSystemProcessesWindows(dirLockMaxProcScan)
	owned := func(list []LockerProcess, includeParent bool) []LockerProcess {
		var out []LockerProcess
		for _, proc := range list {
			if (includeParent && proc.PID == parentPID) || (procs[proc.PID].parentPID == parentPID && strings.EqualFold(proc.Name, "ping.exe") && proc.StartTime != 0) {
				out = append(out, proc)
			}
		}
		return out
	}
	lockersB, err := FindLockingProcesses(projB)
	lockersB = owned(lockersB, false)
	if err != nil {
		t.Fatalf("FindLockingProcesses(projB): %v", err)
	}
	t.Cleanup(func() {
		if parentCmd.Process != nil {
			_ = parentCmd.Process.Kill()
			_, _ = parentCmd.Process.Wait()
		}
		if len(lockersB) > 0 {
			_ = TerminateLockers(lockersB, true)
		}
		if remB, _ := FindLockingProcesses(projB); len(remB) > 0 {
			_ = TerminateLockers(owned(remB, false), true)
		}
	})

	var projBChildPID uint32
	for _, lb := range lockersB {
		if lb.PID != parentPID {
			projBChildPID = lb.PID
			break
		}
	}
	if projBChildPID == 0 {
		t.Fatalf("expected child process running in projB, lockersB=%+v", lockersB)
	}

	// 检测 projA 的占用列表：绝不能包含工作在 projB 的子进程
	lockersA, err := FindLockingProcesses(projA)
	if err != nil {
		t.Fatalf("FindLockingProcesses(projA): %v", err)
	}
	foundParent := false
	for _, la := range lockersA {
		if la.PID == parentPID {
			foundParent = true
		}
		if la.PID == projBChildPID {
			t.Fatalf("child process in projB (PID %d) must not be falsely flagged as occupying projA", projBChildPID)
		}
	}
	if !foundParent {
		t.Fatalf("expected parent shell PID %d detected in projA, got %+v", parentPID, lockersA)
	}

	// 终止 projA 的全部占用进程：projA 应成功解锁可删，而 projB 的子进程必须完好存活！
	res := TerminateLockers(owned(lockersA, true), true)
	for _, r := range res {
		if !r.Success {
			t.Fatalf("expected projA locker termination success, got %+v", r)
		}
	}
	_, _ = parentCmd.Process.Wait()

	if !processExists(projBChildPID) {
		t.Fatalf("terminating projA shell killed unrelated child process PID %d running in projB!", projBChildPID)
	}
	if err := os.RemoveAll(projA); err != nil {
		t.Fatalf("expected projA cleanly removable after terminating projA lockers: %v", err)
	}
}

func TestWindowEvidenceRequiresExactFullPath(t *testing.T) {
	t.Parallel()
	target := "D:\\team\\api"
	norm := normalizeWinDirPrefix(target)
	for _, title := range []string{
		"main.go - api - Visual Studio Code",
		"main.go - D:\\team\\api backup - Visual Studio Code",
		"main.go - D:\\team\\api-old - Visual Studio Code",
		"D:\\team\\api - other - Visual Studio Code",
		"D:\\team\\api [WSL: Ubuntu] - Visual Studio Code",
	} {
		if full, _ := matchIDEWindowToTargetDir(title, target, norm, "Code.exe"); full {
			t.Errorf("unsafe title accepted: %s", title)
		}
	}
	if full, _ := matchIDEWindowToTargetDir("main.go - D:\\team\\api - Visual Studio Code", target, norm, "Code.exe"); !full {
		t.Fatal("exact absolute project rejected")
	}
	if commandLineReferencesDirWin("test.exe \"D:\\team\\api;copy\\file.txt\"", norm) {
		t.Fatal("semicolon truncated a filename")
	}
	if commandLineReferencesDirWin("test.exe file:///D:/team/api%252Ffoo", norm) {
		t.Fatal("URI was decoded twice")
	}
	if isPathInsideDirWin("\\\\wsl$\\Ubuntu\\home\\me\\Api", normalizeWinDirPrefix("\\\\wsl.localhost\\Ubuntu\\home\\me\\api")) {
		t.Fatal("WSL path case conflated")
	}
}

func TestLockerRefusesStaleDirectoryAndArgumentOnly(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	elsewhere := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestFileLockArgChild$", "--", dir)
	cmd.Dir = elsewhere
	cmd.Env = append(os.Environ(), "AGENTDECK_ARG_CHILD=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	pid := uint32(cmd.Process.Pid)
	report, err := InspectFileLocksDetailed(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, lp := range report.Lockers {
		if lp.PID == pid {
			t.Fatal("a path argument alone must not authorize closing a process")
		}
	}
	old := LockerProcess{PID: pid, StartTime: queryProcessStartTime(pid), Name: filepath.Base(os.Args[0]), observedPath: dir}
	if old.StartTime == 0 {
		t.Fatal("missing test process")
	}
	_ = TerminateLockers([]LockerProcess{old}, true)
	if !processExists(pid) {
		t.Fatal("process was killed after releasing the directory")
	}
}

func TestFileLockArgChild(t *testing.T) {
	if os.Getenv("AGENTDECK_ARG_CHILD") != "1" {
		return
	}
	time.Sleep(45 * time.Second)
}

// This helper owns both top-level windows; it never touches an installed IDE.
func TestIDEWindowFixture(t *testing.T) {
	if os.Getenv("AGENTDECK_IDE_FIXTURE") != "1" {
		return
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	cls, _ := windows.UTF16PtrFromString("STATIC")
	create := modUser32.NewProc("CreateWindowExW")
	destroy := modUser32.NewProc("DestroyWindow")
	peek := modUser32.NewProc("PeekMessageW")
	dispatch := modUser32.NewProc("DispatchMessageW")
	var ids []uintptr
	for _, project := range []string{os.Getenv("AGENTDECK_IDE_TARGET"), os.Getenv("AGENTDECK_IDE_TARGET") + " backup"} {
		title, _ := windows.UTF16PtrFromString("main.go - " + project + " - Visual Studio Code")
		hwnd, _, err := create.Call(0x08000080, uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(title)), 0x90000000, 32000, 32000, 1, 1, 0, 0, 0, 0)
		if hwnd == 0 {
			t.Fatal(err)
		}
		ids = append(ids, hwnd)
		defer destroy.Call(hwnd)
	}
	fmt.Println(ids[0], ids[1])
	deadline := time.Now().Add(35 * time.Second)
	for time.Now().Before(deadline) {
		var msg [12]uintptr
		if ok, _, _ := peek.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, 1); ok != 0 {
			dispatch.Call(uintptr(unsafe.Pointer(&msg)))
		} else {
			time.Sleep(10 * time.Millisecond)
		}
	}
}

func TestIDEWindowOnlyClosesUniqueFullPath(t *testing.T) {
	base := t.TempDir()
	exe := filepath.Join(base, "Code.exe")
	binary, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(exe, binary, 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(base, "project")
	if err = os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestIDEWindowFixture$")
	cmd.Dir = target
	cmd.Env = append(os.Environ(), "AGENTDECK_IDE_FIXTURE=1", "AGENTDECK_IDE_TARGET="+target)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	var first, second uintptr
	if _, err = fmt.Fscanln(stdout, &first, &second); err != nil || first == 0 || second == 0 {
		t.Fatalf("missing fixture windows %v %d %d", err, first, second)
	}
	lockers, err := FindLockingProcesses(target)
	if err != nil {
		t.Fatal(err)
	}
	for _, lp := range lockers {
		if lp.PID != uint32(cmd.Process.Pid) {
			continue
		}
		if lp.WindowHandle != first || lp.ManualCloseOnly || !lp.WindowCloseOnly {
			t.Fatalf("wrong binding: %+v", lp)
		}
		res := TerminateLockers([]LockerProcess{lp}, true)
		if len(res) != 1 || !res[0].Success || isValidWindow(first) || !isValidWindow(second) || !processExists(lp.PID) {
			t.Fatalf("shared host or sibling mishandled: %+v", res)
		}
		return
	}
	t.Fatal("fixture host missing from probe")
}
