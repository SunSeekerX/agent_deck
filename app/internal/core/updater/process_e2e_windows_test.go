//go:build windows

package updater

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/core/instance"
)

const (
	e2eRoleEnv      = "AGENT_DECK_UPDATER_E2E_ROLE"
	e2eDataDirEnv   = "AGENT_DECK_UPDATER_E2E_DATADIR"
	e2eStageDirEnv  = "AGENT_DECK_UPDATER_E2E_STAGEDIR"
	e2eResultEnv    = "AGENT_DECK_UPDATER_E2E_RESULT"
	e2eVersionMagic = "AGENT_DECK_E2E_VER_TAG::"
)

type e2eProcessReport struct {
	Version          string   `json:"version"`
	PID              int      `json:"pid"`
	Args             []string `json:"args"`
	Forwarded        bool     `json:"forwarded"`
	WaitElapsedMs    int64    `json:"waitElapsedMs"`
	RolledBackFrom   string   `json:"rolledBackFrom,omitempty"`
	RolledBackTo     string   `json:"rolledBackTo,omitempty"`
	SkippedUnchanged int      `json:"skippedUnchanged,omitempty"`
	ReplacedFiles    int      `json:"replacedFiles,omitempty"`
}

func TestMain(m *testing.M) {
	// 复用 go test 二进制充当多进程测试 EXE（无 .syso PE 版本资源），仅在子进程测试模式放行缺失版本资源
	if strings.TrimSpace(os.Getenv(e2eRoleEnv)) != "" {
		skipMissingPEVersionInTest = true
	}
	// 1. 优先拦截早期更新内部看门狗/提权助手命令（与真实 app/main.go 保持完全一致顺序）
	if handled, code := HandleInternalUpdateArgs(os.Args[1:]); handled {
		os.Exit(code)
	}
	role := strings.TrimSpace(os.Getenv(e2eRoleEnv))
	if role != "" {
		os.Exit(runUpdaterE2EChild(role))
	}
	os.Exit(m.Run())
}

func readEmbeddedE2EVersion(exePath string) string {
	raw, err := os.ReadFile(exePath)
	if err != nil {
		return ""
	}
	idx := bytes.LastIndex(raw, []byte(e2eVersionMagic))
	if idx < 0 {
		return ""
	}
	tail := string(raw[idx+len(e2eVersionMagic):])
	if nl := strings.IndexByte(tail, '\n'); nl >= 0 {
		tail = tail[:nl]
	}
	return strings.TrimSpace(tail)
}

func copyExecutableWithVersionTag(srcExe, dstExe, ver string) error {
	if err := os.MkdirAll(filepath.Dir(dstExe), 0o755); err != nil {
		return err
	}
	in, err := os.Open(srcExe)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dstExe, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if _, err := fmt.Fprintf(out, "\n%s%s\n", e2eVersionMagic, ver); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func writeE2EReport(path string, rep e2eProcessReport) {
	if strings.TrimSpace(path) == "" {
		return
	}
	raw, _ := json.MarshalIndent(rep, "", "  ")
	tmp := path + ".tmp"
	if os.WriteFile(tmp, raw, 0o644) == nil {
		_ = os.Rename(tmp, path)
	}
}

func runUpdaterE2EChild(role string) int {
	exePath, err := os.Executable()
	if err != nil {
		return 10
	}
	ver := readEmbeddedE2EVersion(exePath)
	appDir := filepath.Dir(exePath)
	dataDir := os.Getenv(e2eDataDirEnv)
	resultPath := os.Getenv(e2eResultEnv)

	// 场景 4（模拟新版在加载器 / init() 阶段直接崩掉，完全无法进入 main() / CheckUpdatedStart()！）
	if role == "pre_main_crash_v3_watchdog" && ver == "3" {
		return 135 // 模拟 STATUS_DLL_NOT_FOUND / init panic，在任何主逻辑前秒退
	}

	// 1. 模拟 main() 最早期的更新锁等待与旧映像转发（超时必须中止而非继续启动）
	waitStart := time.Now()
	waitCtx, cancelWait := context.WithTimeout(context.Background(), 10*time.Second)
	forwarded, werr := WaitIfUpdatingAndForward(waitCtx, exePath, os.Args[1:])
	cancelWait()
	waitElapsed := time.Since(waitStart).Milliseconds()
	if werr != nil {
		return 19
	}
	if forwarded {
		writeE2EReport(resultPath+".forwarded", e2eProcessReport{
			Version:       ver,
			PID:           os.Getpid(),
			Args:          os.Args[1:],
			Forwarded:     true,
			WaitElapsedMs: waitElapsed,
		})
		return 0
	}

	// 2. 先获取目录级单实例锁（确保更新期间并发双击转发退出的子进程绝不会提前写 Started=true 触发误回滚！）
	relaunchWait := false
	for _, a := range os.Args[1:] {
		if a == "--relaunch-wait" {
			relaunchWait = true
			break
		}
	}
	acqCtx, cancelAcq := context.WithTimeout(context.Background(), 15*time.Second)
	broker, isPrimary, err := instance.Acquire(acqCtx, dataDir, instance.Launch{Args: os.Args[1:]}, relaunchWait)
	cancelAcq()
	if err != nil {
		return 11
	}
	if !isPrimary {
		// 非主实例：已成功将启动参数转发给运行中的旧实例，直接退出，绝不触碰 state.json！
		return 0
	}
	if broker == nil {
		return 12
	}

	// 3. 赢得单实例主身份后再执行启动健康看门狗（若回滚重拉旧版，先释放单实例锁）
	releaseBroker := func() {
		if broker != nil {
			broker.Close()
			broker = nil
		}
	}
	if sr := CheckUpdatedStart(appDir, dataDir, ver, releaseBroker); sr.Action == StartActionRelaunched {
		releaseBroker()
		return 0
	} else if sr.Action == StartActionAbort {
		releaseBroker()
		return 18
	}

	// 场景 3 坏版本 v3：进入 CheckUpdatedStart 后故意在 ConfirmHealthyStart 之前崩溃退出
	if role == "crash_v3_then_rollback" && ver == "3" {
		releaseBroker()
		return 42
	}

	// 场景 1 / 场景 4：运行中的旧进程持有 lib/unchanged.dll 句柄，原地热替换并带独立看门狗平滑自重启
	if (role == "inplace_upgrade_v1_to_v2" && ver == "1") || (role == "pre_main_crash_v3_watchdog" && ver == "2" && !IsRolledBackVersion(dataDir, "3")) {
		dllHandle, derr := os.Open(filepath.Join(appDir, "lib", "unchanged.dll"))
		if derr != nil {
			releaseBroker()
			return 13
		}
		defer dllHandle.Close()

		toVer := "2"
		if role == "pre_main_crash_v3_watchdog" {
			toVer = "3"
		}
		stageDir := os.Getenv(e2eStageDirEnv)
		logPath := filepath.Join(dataDir, "updater.log")
		res, aerr := ApplyInPlace(stageDir, appDir, ver, toVer, logPath)
		if aerr != nil {
			releaseBroker()
			return 14
		}
		writeE2EReport(resultPath+".old", e2eProcessReport{
			Version:          ver,
			PID:              os.Getpid(),
			SkippedUnchanged: res.SkippedUnchanged,
			ReplacedFiles:    res.ReplacedFiles,
		})
		ScheduleRelaunchWithWatchdog(exePath, appDir, dataDir, ver, toVer, []string{"--module=gateway"})
		broker.StopAccepting()
		ConfirmHealthyStart()
		releaseBroker()
		if rerr := ExecuteScheduledRelaunch(); rerr != nil {
			return 15
		}
		return 0
	}

	// 正常健康启动（v2 升级落地 / 转发落地 / 看门狗自动回滚恢复）
	ConfirmHealthyStart()
	rep := e2eProcessReport{
		Version:       ver,
		PID:           os.Getpid(),
		Args:          os.Args[1:],
		WaitElapsedMs: waitElapsed,
	}
	if notice, ok := ConsumeRolledBackNotice(dataDir); ok {
		rep.RolledBackFrom = notice.RolledBackVersion
		rep.RolledBackTo = notice.RestoredVersion
	}
	writeE2EReport(resultPath, rep)
	releaseBroker()
	return 0
}

func waitForE2EReport(t *testing.T, path string, timeout time.Duration) e2eProcessReport {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(path)
		if err == nil && len(raw) > 0 {
			var rep e2eProcessReport
			if json.Unmarshal(raw, &rep) == nil && rep.Version != "" {
				return rep
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for E2E report at %s", path)
	return e2eProcessReport{}
}

func TestWindowsProcessE2EInPlaceHotSwapConcurrentLaunchAndCrashRollback(t *testing.T) {
	prevSkip := skipMissingPEVersionInTest
	skipMissingPEVersionInTest = true
	t.Cleanup(func() { skipMissingPEVersionInTest = prevSkip })

	selfExe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	root := t.TempDir()
	appDir := filepath.Join(root, "app")
	dataDir := filepath.Join(appDir, "data")
	stageV2 := filepath.Join(root, "stage_v2")
	stageV3 := filepath.Join(root, "stage_v3")
	if err := os.MkdirAll(filepath.Join(appDir, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(stageV2, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(stageV3, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 构造共享未变更 DLL + 用户数据 + portable.flag
	unchangedBytes := bytes.Repeat([]byte("ZVEC-UNCHANGED-DLL-DATA-"), 4096)
	unchangedDst := filepath.Join(appDir, "lib", "unchanged.dll")
	if err := os.WriteFile(unchangedDst, unchangedBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageV2, "lib", "unchanged.dll"), unchangedBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageV3, "lib", "unchanged.dll"), unchangedBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "user_config.json"), []byte(`{"theme":"obsidian"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "portable.flag"), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 复制测试二进制并写入不同版本标记，生成 3 个真实 Windows 可执行文件
	appExe := filepath.Join(appDir, "agent_deck.exe")
	if err := copyExecutableWithVersionTag(selfExe, appExe, "1"); err != nil {
		t.Fatal(err)
	}
	if err := copyExecutableWithVersionTag(selfExe, filepath.Join(stageV2, "agent_deck.exe"), "2"); err != nil {
		t.Fatal(err)
	}
	if err := copyExecutableWithVersionTag(selfExe, filepath.Join(stageV3, "agent_deck.exe"), "3"); err != nil {
		t.Fatal(err)
	}
	unchangedInfoBefore, err := os.Stat(unchangedDst)
	if err != nil {
		t.Fatal(err)
	}

	// === 场景 1：真实运行中进程原地热替换 v1 -> v2（零 PowerShell、持有未变 DLL 句柄、平滑释放单实例锁自重启）===
	t.Run("running_process_inplace_hotswap_and_relaunch", func(t *testing.T) {
		resPath := filepath.Join(root, "scene1_result.json")
		cmd := exec.Command(appExe)
		cmd.Dir = appDir
		cmd.Env = append(os.Environ(),
			e2eRoleEnv+"=inplace_upgrade_v1_to_v2",
			e2eDataDirEnv+"="+dataDir,
			e2eStageDirEnv+"="+stageV2,
			e2eResultEnv+"="+resPath,
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("v1 process failed: %v (output=%s)", err, string(out))
		}

		v1Rep := waitForE2EReport(t, resPath+".old", 5*time.Second)
		if v1Rep.SkippedUnchanged < 1 || v1Rep.ReplacedFiles < 1 {
			t.Fatalf("expected unchanged DLL skipped and exe replaced, got %+v", v1Rep)
		}
		v2Rep := waitForE2EReport(t, resPath, 10*time.Second)
		if v2Rep.Version != "2" {
			t.Fatalf("expected relaunched process version 2, got %+v", v2Rep)
		}
		hasRelaunchArg := false
		for _, a := range v2Rep.Args {
			if a == "--module=gateway" {
				hasRelaunchArg = true
			}
		}
		if !hasRelaunchArg {
			t.Fatalf("expected relaunched v2 process to preserve launch args, got %v", v2Rep.Args)
		}
		unchangedInfoAfter, err := os.Stat(unchangedDst)
		if err != nil {
			t.Fatal(err)
		}
		if !unchangedInfoAfter.ModTime().Equal(unchangedInfoBefore.ModTime()) {
			t.Fatalf("unchanged DLL mtime changed: before=%v after=%v", unchangedInfoBefore.ModTime(), unchangedInfoAfter.ModTime())
		}
		rawCfg, err := os.ReadFile(filepath.Join(dataDir, "user_config.json"))
		if err != nil || string(rawCfg) != `{"theme":"obsidian"}` {
			t.Fatalf("user data corrupted after in-place update: %q err=%v", string(rawCfg), err)
		}
		if _, err := os.Stat(filepath.Join(appDir, "portable.flag")); err != nil {
			t.Fatalf("portable.flag missing after in-place update: %v", err)
		}
	})

	// === 场景 2：更新中并发双击启动（Mutex 阻塞等待 + 检测到旧映像被移入 .update_previous 自动转发至原位 v2）===
	t.Run("concurrent_double_click_waits_for_lock_and_forwards_relocated_image", func(t *testing.T) {
		resPath := filepath.Join(root, "scene2_result.json")
		prevDir := filepath.Join(appDir, updatePreviousDirName)
		if err := os.MkdirAll(prevDir, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(prevDir) })
		relocatedOldExe := filepath.Join(prevDir, "agent_deck.exe")
		if err := copyExecutableWithVersionTag(selfExe, relocatedOldExe, "1"); err != nil {
			t.Fatal(err)
		}
		if err := writeRollbackState(prevDir, updateRollbackState{
			TxID:        "tx-scene2",
			AppDir:      appDir,
			Phase:       updatePhasePendingStart,
			FromVersion: "1",
			ToVersion:   "2",
			Replaced:    []string{"agent_deck.exe"},
		}); err != nil {
			t.Fatal(err)
		}

		// 模拟另一个进程正持有目录更新锁（持续 450ms）
		lockCtx, cancelLock := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelLock()
		lock, err := AcquireUpdateLock(lockCtx, appDir)
		if err != nil {
			t.Fatalf("AcquireUpdateLock: %v", err)
		}

		// 并发拉起位于 .update_previous 中的旧映像（模拟用户双击瞬间旧 exe 刚被改名移位）
		cmd := exec.Command(relocatedOldExe, "--double-clicked-arg")
		cmd.Dir = appDir
		cmd.Env = append(os.Environ(),
			e2eRoleEnv+"=normal_start",
			e2eDataDirEnv+"="+dataDir,
			e2eResultEnv+"="+resPath,
		)
		if err := cmd.Start(); err != nil {
			lock.Release()
			t.Fatalf("start relocated old process: %v", err)
		}
		time.Sleep(450 * time.Millisecond)
		lock.Release()

		if err := cmd.Wait(); err != nil {
			t.Fatalf("relocated old process exited with error: %v", err)
		}

		fwdRep := waitForE2EReport(t, resPath+".forwarded", 5*time.Second)
		if !fwdRep.Forwarded || fwdRep.WaitElapsedMs < 250 {
			t.Fatalf("expected old image to block on update lock and forward to new image, got %+v", fwdRep)
		}
		newRep := waitForE2EReport(t, resPath, 10*time.Second)
		if newRep.Version != "2" {
			t.Fatalf("expected forwarded launch to run in-place v2, got %+v", newRep)
		}
		hasArg := false
		for _, a := range newRep.Args {
			if a == "--double-clicked-arg" {
				hasArg = true
			}
		}
		if !hasArg {
			t.Fatalf("expected forwarded launch to preserve user args, got %v", newRep.Args)
		}
		_ = os.RemoveAll(prevDir)
	})

	// === 场景 3：坏版本 v3 首启崩溃 → 再次启动触发看门狗全自动回滚回 v2 并拉起健康 v2 ===
	t.Run("crash_before_first_window_triggers_watchdog_auto_rollback", func(t *testing.T) {
		// 先将健康的 v2 热替换为坏版本 v3
		if _, err := ApplyInPlace(stageV3, appDir, "2", "3", filepath.Join(dataDir, "updater_v3.log")); err != nil {
			t.Fatalf("ApplyInPlace v2->v3: %v", err)
		}
		if got := readEmbeddedE2EVersion(appExe); got != "3" {
			t.Fatalf("expected appExe on disk to be v3 before crash test, got %q", got)
		}

		resPath := filepath.Join(root, "scene3_result.json")
		env := append(os.Environ(),
			e2eRoleEnv+"=crash_v3_then_rollback",
			e2eDataDirEnv+"="+dataDir,
			e2eResultEnv+"="+resPath,
		)

		// 第 1 次启动坏版本 v3：进入 CheckUpdatedStart 写 started=true 后立即崩溃退出 (exit 42)
		cmd1 := exec.Command(appExe)
		cmd1.Dir = appDir
		cmd1.Env = env
		err1 := cmd1.Run()
		if err1 == nil {
			t.Fatal("expected broken v3 first start to crash with exit 42")
		}

		// 第 2 次启动（模拟用户重开）：看门狗检测到上次崩溃 -> 自动回滚回 v2 并重新拉起健康的 v2
		cmd2 := exec.Command(appExe)
		cmd2.Dir = appDir
		cmd2.Env = env
		if out, err := cmd2.CombinedOutput(); err != nil {
			t.Fatalf("second start (rollback trigger) failed: %v (output=%s)", err, string(out))
		}

		restoredRep := waitForE2EReport(t, resPath, 10*time.Second)
		if restoredRep.Version != "2" {
			t.Fatalf("expected watchdog to restore and launch healthy v2, got %+v", restoredRep)
		}
		if restoredRep.RolledBackFrom != "3" || restoredRep.RolledBackTo != "2" {
			t.Fatalf("expected rolled-back notice 3->2 consumed by restored v2, got %+v", restoredRep)
		}
		if got := readEmbeddedE2EVersion(appExe); got != "2" {
			t.Fatalf("expected appExe on disk restored to v2, got %q", got)
		}
		if !IsRolledBackVersion(dataDir, "3") {
			t.Fatal("expected broken v3 to be marked as rolled back to prevent auto-update loop")
		}
	})

	// === 场景 4（#2 回归）：替换完成但旧主实例仍在运行时双击启动新版转发退出，绝不误判为崩溃回滚！===
	t.Run("double_click_while_old_primary_still_running_does_not_trigger_rollback", func(t *testing.T) {
		s4Root := t.TempDir()
		s4App := filepath.Join(s4Root, "app")
		s4Data := filepath.Join(s4App, "data")
		s4Stage := filepath.Join(s4Root, "stage_v2")
		for _, d := range []string{filepath.Join(s4App, "lib"), s4Data, filepath.Join(s4Stage, "lib")} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(s4App, "lib", "unchanged.dll"), unchangedBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(s4Stage, "lib", "unchanged.dll"), unchangedBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		s4Exe := filepath.Join(s4App, "agent_deck.exe")
		if err := copyExecutableWithVersionTag(selfExe, s4Exe, "1"); err != nil {
			t.Fatal(err)
		}
		if err := copyExecutableWithVersionTag(selfExe, filepath.Join(s4Stage, "agent_deck.exe"), "2"); err != nil {
			t.Fatal(err)
		}
		if _, err := ApplyInPlace(s4Stage, s4App, "1", "2", filepath.Join(s4Data, "updater_s4.log")); err != nil {
			t.Fatalf("ApplyInPlace v1->v2: %v", err)
		}

		// 模拟旧主进程仍持有 s4Data 单实例锁
		holdCtx, cancelHold := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelHold()
		oldBroker, isPri, err := instance.Acquire(holdCtx, s4Data, instance.Launch{}, false)
		if err != nil || !isPri || oldBroker == nil {
			t.Fatalf("hold old instance failed: pri=%v err=%v", isPri, err)
		}

		// 此时用户双击启动已落位的新版 v2：应转发给 oldBroker 并直接退出，绝不把 state.Started 改成 true！
		resPath := filepath.Join(s4Root, "scene4_result.json")
		dblCmd := exec.Command(s4Exe, "--module=agents")
		dblCmd.Dir = s4App
		dblCmd.Env = append(os.Environ(),
			e2eRoleEnv+"=normal_start",
			e2eDataDirEnv+"="+s4Data,
			e2eResultEnv+"="+resPath,
		)
		if out, err := dblCmd.CombinedOutput(); err != nil {
			oldBroker.Close()
			t.Fatalf("double-click forwarded launch failed: %v (%s)", err, string(out))
		}
		stMid, err := readRollbackState(filepath.Join(s4App, updatePreviousDirName))
		if err != nil || stMid.Started {
			oldBroker.Close()
			t.Fatalf("forwarded non-primary launch must NOT set Started=true! st=%+v err=%v", stMid, err)
		}

		// 释放旧主进程锁，真正启动新版 v2 主实例 -> 必须正常进入健康 v2，绝不误回滚回 v1！
		oldBroker.Close()
		realCmd := exec.Command(s4Exe, "--relaunch-wait")
		realCmd.Dir = s4App
		realCmd.Env = append(os.Environ(),
			e2eRoleEnv+"=normal_start",
			e2eDataDirEnv+"="+s4Data,
			e2eResultEnv+"="+resPath,
		)
		if out, err := realCmd.CombinedOutput(); err != nil {
			t.Fatalf("primary v2 launch failed: %v (%s)", err, string(out))
		}
		rep := waitForE2EReport(t, resPath, 5*time.Second)
		if rep.Version != "2" {
			t.Fatalf("expected healthy v2 without false rollback, got %+v", rep)
		}
		if got := readEmbeddedE2EVersion(s4Exe); got != "2" {
			t.Fatalf("expected appExe to stay v2, got %q", got)
		}
	})

	// === 场景 5（#5 回归）：坏版本 v3 根本进不了 main() 直接秒崩 -> 独立存活的旧版看门狗自动回滚并拉起健康 v2 ===
	t.Run("broken_new_exe_fails_before_main_recovered_by_independent_watchdog", func(t *testing.T) {
		s5Root := t.TempDir()
		s5App := filepath.Join(s5Root, "app")
		s5Data := filepath.Join(s5App, "data")
		s5Stage := filepath.Join(s5Root, "stage_v3")
		for _, d := range []string{filepath.Join(s5App, "lib"), s5Data, filepath.Join(s5Stage, "lib")} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(s5App, "lib", "unchanged.dll"), unchangedBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(s5Stage, "lib", "unchanged.dll"), unchangedBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		s5Exe := filepath.Join(s5App, "agent_deck.exe")
		if err := copyExecutableWithVersionTag(selfExe, s5Exe, "2"); err != nil {
			t.Fatal(err)
		}
		if err := copyExecutableWithVersionTag(selfExe, filepath.Join(s5Stage, "agent_deck.exe"), "3"); err != nil {
			t.Fatal(err)
		}

		resPath := filepath.Join(s5Root, "scene5_result.json")
		// 启动健康 v2，原地替换到会在 main() 前秒崩的 v3，并带独立看门狗拉起 v3
		cmd := exec.Command(s5Exe)
		cmd.Dir = s5App
		cmd.Env = append(os.Environ(),
			e2eRoleEnv+"=pre_main_crash_v3_watchdog",
			e2eDataDirEnv+"="+s5Data,
			e2eStageDirEnv+"="+s5Stage,
			e2eResultEnv+"="+resPath,
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("v2 upgrade launcher failed: %v (%s)", err, string(out))
		}

		// 无需任何人工二次双击：独立旧版看门狗应自动发现 v3 秒崩 -> 回滚回 v2 -> 重新拉起健康 v2！
		restoredRep := waitForE2EReport(t, resPath, 12*time.Second)
		if restoredRep.Version != "2" {
			t.Fatalf("expected independent watchdog to auto-restore healthy v2, got %+v", restoredRep)
		}
		if restoredRep.RolledBackFrom != "3" || restoredRep.RolledBackTo != "2" {
			t.Fatalf("expected rollback notice 3->2 from independent watchdog, got %+v", restoredRep)
		}
		if got := readEmbeddedE2EVersion(s5Exe); got != "2" {
			t.Fatalf("expected appExe on disk restored to v2 by watchdog, got %q", got)
		}
	})

	// === 场景 6（#10 回归）：等待更新锁超时必须返回明确错误 ErrUpdateLockTimeout，严禁吞错继续启动 ===
	t.Run("wait_update_lock_timeout_returns_explicit_error", func(t *testing.T) {
		lock, err := AcquireUpdateLock(context.Background(), appDir)
		if err != nil {
			t.Fatalf("AcquireUpdateLock: %v", err)
		}
		defer lock.Release()

		shortCtx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
		defer cancel()
		forwarded, werr := WaitIfUpdatingAndForward(shortCtx, appExe, nil)
		if forwarded {
			t.Fatal("expected forwarded=false on update lock timeout")
		}
		if werr == nil || !strings.Contains(werr.Error(), ErrUpdateLockTimeout.Error()) {
			t.Fatalf("expected ErrUpdateLockTimeout, got %v", werr)
		}
	})

	// === 场景 7（#5 回归）：UAC 提权助手从 targetDir\agent_deck.exe 启动后立刻自复制到外部临时目录重执并退出，彻底解锁目标 EXE ===
	t.Run("elevated_helper_reexecs_outside_target_dir_and_unlocks_main_exe", func(t *testing.T) {
		s7Root := t.TempDir()
		s7App := filepath.Join(s7Root, "protected_app")
		s7Data := filepath.Join(s7Root, "data")
		for _, d := range []string{s7App, s7Data} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		s7Exe := filepath.Join(s7App, "agent_deck.exe")
		if err := copyExecutableWithVersionTag(selfExe, s7Exe, "5"); err != nil {
			t.Fatal(err)
		}
		dummyArchive := filepath.Join(s7Root, "dummy.zip")
		if err := os.WriteFile(dummyArchive, []byte("dummy"), 0o644); err != nil {
			t.Fatal(err)
		}
		hf, err := PrepareElevatedHandoff(s7Data)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(CancelElevatedHandoff)

		cmd := exec.Command(s7Exe,
			"--updater-elevated-apply",
			"--archive", dummyArchive,
			"--archive-kind", "portable",
			"--expected-sha256", strings.Repeat("a", 64),
			"--target", s7App,
			"--from", "5",
			"--to", "6",
			"--data-dir", s7Data,
			"--parent-pid", "0",
			"--handoff-file", hf,
		)
		cmd.Dir = s7App
		if err := cmd.Start(); err != nil {
			t.Fatalf("start stub elevated helper: %v", err)
		}
		stubPID := cmd.Process.Pid
		// 原 targetDir\agent_deck.exe 进程必须立刻把自身拷贝到外部目录重执并秒退（exit 0）
		if err := cmd.Wait(); err != nil {
			t.Fatalf("regression #5: stub elevated helper inside targetDir did not exit cleanly after reexec: %v", err)
		}

		// 等待外部重执后的独立助手写出 .helper (ready)
		var helperRec elevatedHandoffHelperRecord
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			if rec, ok := readElevatedHandoffHelper(hf); ok && rec.HelperPID > 0 {
				helperRec = rec
				break
			}
			time.Sleep(30 * time.Millisecond)
		}
		if helperRec.HelperPID <= 0 || helperRec.HelperPID == stubPID {
			t.Fatalf("regression #5: expected distinct reexec helper PID outside targetDir, stubPID=%d helperRec=%+v", stubPID, helperRec)
		}
		defer func() {
			CancelElevatedHandoff()
			if waitProcessExit(helperRec.HelperPID, 5*time.Second) && helperRec.HelperExe != "" {
				if !cleanupOwnedHelperDir(filepath.Dir(helperRec.HelperExe), time.Now()) {
					t.Errorf("owned helper cleanup failed: %s", helperRec.HelperExe)
				}
			}
		}()

		// 关键断言：此时外部助手仍在运行等待提交，而 targetDir\agent_deck.exe 已被彻底卸载，支持单步 MoveFileExW 零空窗替换！
		replacement := filepath.Join(s7App, "replacement_probe.tmp")
		if err := os.WriteFile(replacement, makeMinimalTestPE(6), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := tryAtomicMoveReplace(replacement, s7Exe); err != nil {
			t.Fatalf("regression #5: targetDir/agent_deck.exe is STILL locked while elevated helper is alive! err=%v", err)
		}

		// 取消交接后外部助手必须立即退出
		CancelElevatedHandoff()
		if !waitProcessExit(helperRec.HelperPID, 5*time.Second) {
			t.Fatalf("regression #5: reexec elevated helper (PID=%d) did not exit after cancel", helperRec.HelperPID)
		}
	})
}
