package ui

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/core/updater"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// makeMinimalTestPE 构造 1024 字节真实 PE32+ 可执行文件（含 .rsrc / VS_FIXEDFILEINFO），供严格 PE 校验测试使用。
func makeMinimalTestPE(major uint16) []byte {
	buf := make([]byte, 0x400)
	buf[0], buf[1] = 'M', 'Z'
	binary.LittleEndian.PutUint32(buf[0x3C:0x40], 0x80)
	copy(buf[0x80:0x84], []byte{'P', 'E', 0, 0})
	binary.LittleEndian.PutUint16(buf[0x84:0x86], 0x8664)
	binary.LittleEndian.PutUint16(buf[0x86:0x88], 1)
	binary.LittleEndian.PutUint16(buf[0x94:0x96], 0xF0)
	binary.LittleEndian.PutUint16(buf[0x96:0x98], 0x0022)
	binary.LittleEndian.PutUint16(buf[0x98:0x9A], 0x020B)
	binary.LittleEndian.PutUint32(buf[0xB8:0xBC], 0x1000)
	binary.LittleEndian.PutUint32(buf[0xBC:0xC0], 0x200)
	binary.LittleEndian.PutUint32(buf[0xD0:0xD4], 0x2000)
	binary.LittleEndian.PutUint32(buf[0xD4:0xD8], 0x200)
	binary.LittleEndian.PutUint16(buf[0xDC:0xDE], 2)
	binary.LittleEndian.PutUint32(buf[0x104:0x108], 16)
	binary.LittleEndian.PutUint32(buf[0x118:0x11C], 0x1000)
	binary.LittleEndian.PutUint32(buf[0x11C:0x120], 0x200)
	copy(buf[0x188:0x190], []byte(".rsrc\x00\x00\x00"))
	binary.LittleEndian.PutUint32(buf[0x190:0x194], 0x200)
	binary.LittleEndian.PutUint32(buf[0x194:0x198], 0x1000)
	binary.LittleEndian.PutUint32(buf[0x198:0x19C], 0x200)
	binary.LittleEndian.PutUint32(buf[0x19C:0x1A0], 0x200)
	binary.LittleEndian.PutUint32(buf[0x1AC:0x1B0], 0x40000040)
	r := buf[0x200:]
	binary.LittleEndian.PutUint16(r[0x0E:0x10], 1)
	binary.LittleEndian.PutUint32(r[0x10:0x14], 16)
	binary.LittleEndian.PutUint32(r[0x14:0x18], 0x80000018)
	binary.LittleEndian.PutUint16(r[0x26:0x28], 1)
	binary.LittleEndian.PutUint32(r[0x28:0x2C], 1)
	binary.LittleEndian.PutUint32(r[0x2C:0x30], 0x80000030)
	binary.LittleEndian.PutUint16(r[0x3E:0x40], 1)
	binary.LittleEndian.PutUint32(r[0x40:0x44], 0x0409)
	binary.LittleEndian.PutUint32(r[0x44:0x48], 0x00000048)
	binary.LittleEndian.PutUint32(r[0x48:0x4C], 0x1060)
	binary.LittleEndian.PutUint32(r[0x4C:0x50], 92)
	v := r[0x60:]
	binary.LittleEndian.PutUint16(v[0:2], 92)
	binary.LittleEndian.PutUint16(v[2:4], 52)
	key := "VS_VERSION_INFO\x00"
	for i := 0; i < len(key); i++ {
		binary.LittleEndian.PutUint16(v[6+i*2:8+i*2], uint16(key[i]))
	}
	fi := v[40:]
	binary.LittleEndian.PutUint32(fi[0:4], 0xFEEF04BD)
	binary.LittleEndian.PutUint32(fi[4:8], 0x00010000)
	binary.LittleEndian.PutUint32(fi[8:12], uint32(major)<<16)
	binary.LittleEndian.PutUint32(fi[16:20], uint32(major)<<16)
	binary.LittleEndian.PutUint32(fi[24:28], 0x3F)
	binary.LittleEndian.PutUint32(fi[32:36], 0x00040004)
	binary.LittleEndian.PutUint32(fi[36:40], 1)
	return buf
}

func TestAppUpdaterStateMachineLifecycleAndModalRender(t *testing.T) {
	h := newStubHost(t, false)
	sf, _, _ := NewFeatureSet()
	if err := sf.Init(h); err != nil {
		t.Fatalf("Settings Init failed: %v", err)
	}
	defer func() { _ = sf.Shutdown(context.Background()) }()
	ctrl := sf.Controller()

	// 1. 验证 AppUpdaterPort 自动注册到宿主服务表
	port, ok := host.UseService[host.AppUpdaterPort](h)
	if !ok || port == nil {
		t.Fatal("expected host.AppUpdaterPort to be registered on Init")
	}
	if snap := port.Snapshot(); snap.Phase != host.AppUpdateIdle {
		t.Fatalf("expected initial phase Idle, got %q", snap.Phase)
	}

	// 2. 订阅更新状态事件并验证状态迁移、防休眠汇报与退出阻塞器
	var events []host.AppUpdateStateChangedEvent
	unsub := uistore.Subscribe(h.Events(), func(ev host.AppUpdateStateChangedEvent) {
		events = append(events, ev)
	})
	defer unsub()

	// 模拟发现新版本 -> 下载中 -> 就绪 -> 正在应用
	ctrl.appUpdate.result = &updater.CheckResult{
		CurrentVersion: "5",
		LatestVersion:  "6",
		HasUpdate:      true,
		Release: &updater.ReleaseInfo{
			Version: "6",
			Notes:   "Fast delta update & crash-safe rollback",
		},
	}
	ctrl.appUpdate.plan = &updater.UpdatePlan{
		TargetVersion: "6",
		InPlace:       true,
		Full:          updater.UpdateAssetRef{Kind: "portable_zip", SizeBytes: 78 << 20},
		Delta:         &updater.UpdateAssetRef{Kind: "delta", SizeBytes: 6 << 20},
	}

	ctrl.appUpdate.phase = host.AppUpdateDownloading
	ctrl.appUpdate.isDelta = true
	ctrl.appUpdate.downloadedBytes = 3 << 20
	ctrl.appUpdate.totalBytes = 6 << 20
	ctrl.appUpdate.percent = 50
	ctrl.appUpdate.speedBps = 2.5 * (1 << 20)
	ctrl.emitAppUpdateState(true)

	if active, reason := ctrl.AwakeActivityReason(); !active || reason == "" {
		t.Fatalf("expected AwakeActivityReason active during Downloading, got active=%v reason=%q", active, reason)
	}
	if blk := sf.BeforeQuit(false); blk != nil {
		t.Fatalf("did not expect QuitBlocker during Downloading, got %+v", blk)
	}

	// 模拟原地替换进行中：必须返回 WaitOnly 阻塞器，且 Escape 不得关闭弹窗
	ctrl.OpenUpdateModal()
	ctrl.appUpdate.phase = host.AppUpdateApplying
	ctrl.appUpdate.mu.Lock()
	ctrl.appUpdate.applyingInFlight = true
	ctrl.appUpdate.mu.Unlock()
	ctrl.emitAppUpdateState(true)

	if blk := sf.BeforeQuit(false); blk == nil || !blk.WaitOnly {
		t.Fatalf("expected WaitOnly QuitBlocker during in-flight apply, got %+v", blk)
	}
	if !h.Overlays().HandleEscape() || !ctrl.appUpdate.modalOpen {
		t.Fatal("expected Escape not to close update modal while AppUpdateApplying")
	}

	// 替换落盘完毕后取消阻塞
	ctrl.appUpdate.mu.Lock()
	ctrl.appUpdate.applyingInFlight = false
	ctrl.appUpdate.mu.Unlock()
	if blk := sf.BeforeQuit(false); blk != nil {
		t.Fatalf("expected nil QuitBlocker once applyingInFlight cleared, got %+v", blk)
	}

	// 3. 遍历全部 6 个更新阶段做无头 GPU 渲染，验证零未追踪信号读与双主题稳定性
	i18n.SetActive("en")
	ctrl.appUpdate.lastCheckedAt = time.Now()
	phases := []host.AppUpdatePhase{
		host.AppUpdateIdle,
		host.AppUpdateChecking,
		host.AppUpdateAvailable,
		host.AppUpdateDownloading,
		host.AppUpdateReady,
		host.AppUpdateApplying,
		host.AppUpdateError,
	}
	for _, pal := range []uikit.Palette{uikit.ObsidianDarkPalette(), uikit.SoftLightPalette()} {
		p := pal
		for _, ph := range phases {
			ctrl.appUpdate.phase = ph
			if ph == host.AppUpdateError {
				ctrl.appUpdate.errMsg = "network timeout"
			} else {
				ctrl.appUpdate.errMsg = ""
			}
			ctrl.appUpdate.modalOpen = true
			ctrl.emitAppUpdateState(false)

			tt := ui.NewTester(func() {
				ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
					ctrl.renderAppUpdateModal(p)
				})
			}, 1280, 800)
			tt.Frame()
			for _, msg := range tt.Untracked() {
				if strings.Contains(msg, "view_update_modal.go") {
					tt.Close()
					t.Fatalf("unexpected untracked signal read in view_update_modal.go (phase=%s): %s", ph, msg)
				}
			}
			tt.Close()
		}
	}

	// 4. 忽略版本：持久化 IgnoredVersion 并复位 Idle + 关闭弹窗
	ctrl.appUpdate.phase = host.AppUpdateReady
	ctrl.appUpdate.modalOpen = true
	port.IgnoreVersion("6")
	if got := h.Config().Updater.IgnoredVersion; got != "6" {
		t.Fatalf("expected IgnoredVersion=6 persisted in config, got %q", got)
	}
	if snap := port.Snapshot(); snap.Phase != host.AppUpdateIdle {
		t.Fatalf("expected Idle phase after IgnoreVersion, got %q", snap.Phase)
	}
	if ctrl.appUpdate.modalOpen {
		t.Fatal("expected update modal closed after IgnoreVersion")
	}
	if len(events) < 3 {
		t.Fatalf("expected AppUpdateStateChangedEvent published across transitions, got %d", len(events))
	}
}

func TestAppUpdaterConfigChangeDoesNotPostponeAutoCheck(t *testing.T) {
	h := newStubHost(t, false)
	sf, _, _ := NewFeatureSet()
	if err := sf.Init(h); err != nil {
		t.Fatalf("Settings Init failed: %v", err)
	}
	defer func() { _ = sf.Shutdown(context.Background()) }()
	ctrl := sf.Controller()

	// 连续发布 3 次与更新无关的配置变更（主题、外观、字号），绝不得重调度自动检查定时器
	uistore.Publish(h.Events(), host.ConfigChangedEvent{Reason: "appearance"})
	uistore.Publish(h.Events(), host.ConfigChangedEvent{Reason: "font_size"})
	uistore.Publish(h.Events(), host.ConfigChangedEvent{Reason: "window_bounds"})

	ctrl.appUpdate.mu.Lock()
	reschedAfterUnrelated := ctrl.appUpdate.schedRescheduleCount
	ctrl.appUpdate.mu.Unlock()
	if reschedAfterUnrelated != 0 {
		t.Fatalf("regression #15: unrelated ConfigChangedEvent rescheduled auto-check %d times", reschedAfterUnrelated)
	}

	// 只有更新配置本身真正变更时，才允许重调度
	h.UpdateConfig(func(c *appcfg.Config) {
		c.Updater.AutoCheck = !c.Updater.AutoCheck
	})
	uistore.Publish(h.Events(), host.ConfigChangedEvent{Reason: "updater"})
	ctrl.appUpdate.mu.Lock()
	reschedAfterUpdater := ctrl.appUpdate.schedRescheduleCount
	ctrl.appUpdate.mu.Unlock()
	if reschedAfterUpdater != 1 {
		t.Fatalf("expected updater config change to reschedule exactly once, got %d", reschedAfterUpdater)
	}
}

func TestAppUpdaterCancelAndRestartDownloadIsolatesStaleTask(t *testing.T) {
	h := newStubHost(t, false)
	h.nonDev = true
	h.layout.TempDir = filepath.Join(h.dataDir, "temp")
	sf, _, _ := NewFeatureSet()
	if err := sf.Init(h); err != nil {
		t.Fatalf("Settings Init failed: %v", err)
	}
	defer func() { _ = sf.Shutdown(context.Background()) }()
	ctrl := sf.Controller()

	// 构造含真实 PE32+ 版本资源（v6）的测试便携 ZIP
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	w, _ := zw.Create("agent_deck/agent_deck.exe")
	_, _ = w.Write(makeMinimalTestPE(6))
	_ = zw.Close()
	zipBytes := zipBuf.Bytes()
	sum := sha256.Sum256(zipBytes)
	zipSHA := hex.EncodeToString(sum[:])

	blockFirst := make(chan struct{})
	firstStarted := make(chan struct{}, 1)
	reqCount := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqCount++
		if reqCount == 1 {
			select {
			case firstStarted <- struct{}{}:
			default:
			}
			select {
			case <-blockFirst:
			case <-r.Context().Done():
				return
			}
		}
		_, _ = w.Write(zipBytes)
	}))
	defer srv.Close()

	ctrl.appUpdate.result = &updater.CheckResult{
		CurrentVersion: "5",
		LatestVersion:  "6",
		HasUpdate:      true,
		Release:        &updater.ReleaseInfo{Version: "6"},
	}
	ctrl.appUpdate.plan = &updater.UpdatePlan{
		TargetVersion: "6",
		InPlace:       true,
		Full: updater.UpdateAssetRef{
			URL:       srv.URL + "/v6.zip",
			SHA256:    zipSHA,
			SizeBytes: int64(len(zipBytes)),
			Kind:      "portable",
		},
	}

	// 启动第 1 次下载，待其进入请求后立刻取消并立刻启动第 2 次下载
	ctrl.StartDownload()
	select {
	case <-firstStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for first download request")
	}
	ctrl.CancelDownload()
	close(blockFirst)

	if ctrl.Snapshot().Phase != host.AppUpdateAvailable {
		t.Fatalf("expected Available after CancelDownload, got %q", ctrl.Snapshot().Phase)
	}

	// 立即启动第 2 次下载，验证旧任务的 defer 不会误清 cancelDownload，且第 2 次独立目录正常进入 Ready
	ctrl.StartDownload()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if ctrl.Snapshot().Phase == host.AppUpdateReady {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if snap := ctrl.Snapshot(); snap.Phase != host.AppUpdateReady {
		t.Fatalf("expected second download to complete cleanly to Ready, got phase=%q err=%q", snap.Phase, snap.Error)
	}
}

func TestAppUpdaterAsyncWindowUpdateReachesReadyAndError(t *testing.T) {
	// #1 回归：真实 Window.Update() 是异步队列执行。工作协程提交回调后立即 defer cancel()，
	// 随后主线程才 flush 回调；回调必须基于 downloadSeq 而非 ctx.Err() 判定有效，绝不可卡在 Downloading 或删掉解压目录！
	h := newStubHost(t, false)
	h.nonDev = true
	h.asyncUI = true
	h.layout.TempDir = filepath.Join(h.dataDir, "temp")

	sf, _, _ := NewFeatureSet()
	if err := sf.Init(h); err != nil {
		t.Fatalf("Settings Init failed: %v", err)
	}
	defer func() { _ = sf.Shutdown(context.Background()) }()
	ctrl := sf.Controller()

	// 1. 成功路径（真实 PE32+ v6）
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	w, _ := zw.Create("agent_deck/agent_deck.exe")
	_, _ = w.Write(makeMinimalTestPE(6))
	_ = zw.Close()
	zipBytes := zipBuf.Bytes()
	sum := sha256.Sum256(zipBytes)
	zipSHA := hex.EncodeToString(sum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bad.zip" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write(zipBytes)
	}))
	defer srv.Close()

	ctrl.appUpdate.result = &updater.CheckResult{
		CurrentVersion: "5",
		LatestVersion:  "6",
		HasUpdate:      true,
		Release:        &updater.ReleaseInfo{Version: "6"},
	}
	ctrl.appUpdate.plan = &updater.UpdatePlan{
		TargetVersion: "6",
		InPlace:       true,
		Full: updater.UpdateAssetRef{
			URL:       srv.URL + "/v6.zip",
			SHA256:    zipSHA,
			SizeBytes: int64(len(zipBytes)),
			Kind:      "portable",
		},
	}

	ctrl.StartDownload()
	// 等待后台下载工作协程彻底退出（已执行完 defer cancel()！）之后，再模拟异步主线程 flush UI 队列
	ctrl.appUpdate.mu.Lock()
	doneCh := ctrl.appUpdate.downloadDone
	ctrl.appUpdate.mu.Unlock()
	select {
	case <-doneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for download goroutine to finish and run defer cancel()")
	}

	h.flushUI()
	if snap := ctrl.Snapshot(); snap.Phase != host.AppUpdateReady {
		t.Fatalf("regression #1: async Window.Update after defer cancel() stuck in phase=%q err=%q (want ready)", snap.Phase, snap.Error)
	}
	if ctrl.appUpdate.stagedAppDir == "" {
		t.Fatal("expected stagedAppDir set on Ready")
	}
	if _, err := os.Stat(filepath.Join(ctrl.appUpdate.stagedAppDir, "agent_deck.exe")); err != nil {
		t.Fatalf("regression #1: stagedAppDir was deleted by stale check after defer cancel(): %v", err)
	}
	if ctrl.appUpdate.stagedArchivePath == "" || ctrl.appUpdate.stagedArchiveSHA256 != zipSHA {
		t.Fatalf("expected verified archive metadata recorded for elevated handoff, got path=%q sha=%q", ctrl.appUpdate.stagedArchivePath, ctrl.appUpdate.stagedArchiveSHA256)
	}

	// 2. 错误路径同样必须在 defer cancel() 之后经异步 Window.Update 正确落到 Error，而不是卡在 Downloading
	ctrl.appUpdate.phase = host.AppUpdateAvailable
	ctrl.appUpdate.plan.Full.URL = srv.URL + "/bad.zip"
	ctrl.appUpdate.plan.Full.SHA256 = strings.Repeat("e", 64)
	ctrl.StartDownload()
	ctrl.appUpdate.mu.Lock()
	doneErrCh := ctrl.appUpdate.downloadDone
	ctrl.appUpdate.mu.Unlock()
	select {
	case <-doneErrCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for failed download goroutine to finish")
	}
	h.flushUI()
	if snap := ctrl.Snapshot(); snap.Phase != host.AppUpdateError || snap.Error == "" {
		t.Fatalf("regression #1: async error callback after defer cancel() did not reach Error, got phase=%q err=%q", snap.Phase, snap.Error)
	}
}

func TestAppUpdaterDoubleCancelStillSerializesCacheBarrier(t *testing.T) {
	// #10 回归：A 进行中 -> 取消 A 启动 B -> 立即取消 B 启动 C。
	// B 被取消后虽立刻退出，但 A 尚未释放下载缓存信号量；C 必须继续阻塞等待 A 彻底收尾，绝不可并发进入网络/缓存操作！
	h := newStubHost(t, false)
	h.nonDev = true
	h.layout.TempDir = filepath.Join(h.dataDir, "temp")

	sf, _, _ := NewFeatureSet()
	if err := sf.Init(h); err != nil {
		t.Fatalf("Settings Init failed: %v", err)
	}
	defer func() { _ = sf.Shutdown(context.Background()) }()
	ctrl := sf.Controller()

	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	w, _ := zw.Create("agent_deck/agent_deck.exe")
	_, _ = w.Write(makeMinimalTestPE(6))
	_ = zw.Close()
	zipBytes := zipBuf.Bytes()
	sum := sha256.Sum256(zipBytes)
	zipSHA := hex.EncodeToString(sum[:])

	var reqs atomic.Int32
	aEntered := make(chan struct{})
	releaseA := make(chan struct{})
	ctrl.appUpdate.testAfterCacheAcquired = func(seq uint64) {
		if seq == 1 {
			close(aEntered)
			// 模拟 A 在取消后仍处于本地刷盘/哈希/改名收尾阶段，尚未退出释放缓存信号量
			<-releaseA
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs.Add(1)
		_, _ = w.Write(zipBytes)
	}))
	defer srv.Close()

	ctrl.appUpdate.result = &updater.CheckResult{
		CurrentVersion: "5",
		LatestVersion:  "6",
		HasUpdate:      true,
		Release:        &updater.ReleaseInfo{Version: "6"},
	}
	ctrl.appUpdate.plan = &updater.UpdatePlan{
		TargetVersion: "6",
		InPlace:       true,
		Full: updater.UpdateAssetRef{
			URL:       srv.URL + "/v6.zip",
			SHA256:    zipSHA,
			SizeBytes: int64(len(zipBytes)),
			Kind:      "portable",
		},
	}

	// 启动 A 并确认其已占住下载缓存信号量
	ctrl.StartDownload()
	select {
	case <-aEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for download A to acquire cache barrier")
	}

	// 取消 A -> 启动 B -> 立即取消 B（B 迅速退出） -> 启动 C
	ctrl.CancelDownload()
	ctrl.StartDownload()
	ctrl.appUpdate.mu.Lock()
	bDone := ctrl.appUpdate.downloadDone
	ctrl.appUpdate.mu.Unlock()
	ctrl.CancelDownload()
	select {
	case <-bDone:
	case <-time.After(2 * time.Second):
		t.Fatal("expected canceled queued download B to exit promptly")
	}

	ctrl.StartDownload()
	// 在 A 尚未退出释放信号量前，C 绝不可发起任何网络或缓存操作（reqs 必须仍为 0）
	time.Sleep(180 * time.Millisecond)
	if got := reqs.Load(); got != 0 {
		close(releaseA)
		t.Fatalf("regression #10: download C bypassed serialization barrier after double cancel while A was still active! reqs=%d", got)
	}

	// 放行 A 后，C 立即接管并顺利完成进入 Ready
	close(releaseA)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if ctrl.Snapshot().Phase == host.AppUpdateReady {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if snap := ctrl.Snapshot(); snap.Phase != host.AppUpdateReady {
		t.Fatalf("regression #10: expected download C to reach Ready after A released barrier, got phase=%q err=%q", snap.Phase, snap.Error)
	}
	if got := reqs.Load(); got != 1 {
		t.Fatalf("expected exactly 1 HTTP download request (from C after A exited), got %d", got)
	}
}
