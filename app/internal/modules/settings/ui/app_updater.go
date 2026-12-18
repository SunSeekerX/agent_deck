package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/updater"
	"agent_deck/internal/kit/applog"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"github.com/egoist/mygo"
)

const (
	overlayAppUpdateModal   = "settings_app_update_modal"
	updateFirstCheckDelay   = 5 * time.Second
	updatePeriodicInterval  = 6 * time.Hour
	updateResumeMinInterval = 6 * time.Hour
	updateStaleStageMaxAge  = 7 * 24 * time.Hour
)

type appUpdateState struct {
	mu                     sync.Mutex
	phase                  host.AppUpdatePhase
	modalOpen              bool
	rev                    uint64
	result                 *updater.CheckResult
	plan                   *updater.UpdatePlan
	stagedAppDir           string
	stagedArchivePath      string
	stagedArchiveKind      string
	stagedArchiveSHA256    string
	stagedArchiveSig       string
	stagedInstallerPath    string
	downloadedBytes        int64
	totalBytes             int64
	speedBps               float64
	percent                int
	isDelta                bool
	errMsg                 string
	lastCheckedAt          time.Time
	readyNotifiedVersion   string
	availNotifiedVersion   string
	appliedVersion         string
	applyingInFlight       bool
	downloadSeq            uint64
	downloadDone           chan struct{}
	downloadCacheSem       chan struct{}
	testAfterCacheAcquired func(seq uint64)
	cancelDownload         context.CancelFunc
	schedTimer             *time.Timer
	schedInitialized       bool
	schedAutoCheck         bool
	schedFeedURL           string
	schedGitHubRepo        string
	schedChannel           string
	schedRescheduleCount   int
	powerResumeOff         func()
}

func (m *Controller) initAppUpdater() {
	if m.host == nil {
		return
	}
	m.appUpdate.phase = host.AppUpdateIdle
	host.ProvideService[host.AppUpdaterPort](m.host, m)

	if m.isDemo() {
		return
	}
	layout := m.host.Layout()
	// 后台清理超过 7 天的旧暂存目录，不阻塞主线程启动
	if tmpDir := strings.TrimSpace(layout.TempDir); tmpDir != "" {
		go updater.CleanupStaleUpdateStages(tmpDir, "", updateStaleStageMaxAge)
	}

	// 若上次升级的新版本因启动崩溃触发了看门狗自动回滚，向用户展示一次清晰提示
	if !m.host.IsDev() && strings.TrimSpace(layout.Root) != "" {
		if notice, ok := updater.ConsumeRolledBackNotice(layout.Root); ok {
			title := i18n.Tf("t_settings_updater_rolled_back_title", i18n.Args{"from": strings.TrimPrefix(notice.RestoredVersion, "v")})
			desc := i18n.Tf("t_settings_updater_rolled_back_desc", i18n.Args{"version": strings.TrimPrefix(notice.RolledBackVersion, "v")})
			m.pushToast(title, desc, "warning")
			m.host.Notify(host.NotificationSpec{
				ID:       "updater-rollback-" + notice.RolledBackVersion,
				Category: "system",
				Level:    "warning",
				Title:    title,
				Body:     desc,
			})
		}
	}

	m.captureUpdaterScheduleConfig()
	m.scheduleNextAutoUpdateCheck(updateFirstCheckDelay)
	if !m.host.DisableDesktop() && !m.host.IsDev() {
		m.appUpdate.powerResumeOff = mygo.Power.OnResume(func() {
			m.updateUI(func() {
				if m.shutDown || !m.canAutoCheckUpdates() {
					return
				}
				if m.appUpdate.phase == host.AppUpdateReady || m.appUpdate.phase == host.AppUpdateDownloading || m.appUpdate.phase == host.AppUpdateApplying {
					return
				}
				if !m.appUpdate.lastCheckedAt.IsZero() && time.Since(m.appUpdate.lastCheckedAt) < updateResumeMinInterval {
					return
				}
				m.CheckNow(false)
			})
		})
	}
}

func (m *Controller) stopAppUpdater() {
	m.appUpdate.mu.Lock()
	m.appUpdate.downloadSeq++
	timer := m.appUpdate.schedTimer
	m.appUpdate.schedTimer = nil
	cancel := m.appUpdate.cancelDownload
	m.appUpdate.cancelDownload = nil
	offResume := m.appUpdate.powerResumeOff
	m.appUpdate.powerResumeOff = nil
	m.appUpdate.mu.Unlock()

	if timer != nil {
		timer.Stop()
	}
	if cancel != nil {
		cancel()
	}
	if offResume != nil {
		offResume()
	}
}

func (m *Controller) captureUpdaterScheduleConfig() {
	cfg := m.cfg().Updater
	m.appUpdate.mu.Lock()
	m.appUpdate.schedInitialized = true
	m.appUpdate.schedAutoCheck = cfg.AutoCheck
	m.appUpdate.schedFeedURL = strings.TrimSpace(cfg.FeedURL)
	m.appUpdate.schedGitHubRepo = strings.TrimSpace(cfg.GitHubRepo)
	m.appUpdate.schedChannel = strings.TrimSpace(cfg.Channel)
	m.appUpdate.mu.Unlock()
}

// onUpdaterConfigChanged 仅在更新相关配置字段真实变更时重调度定时检查，
// 主题/语言/字号/窗口记忆等无关配置变更绝不取消 5s 首检或不断延后 6h 周期。
func (m *Controller) onUpdaterConfigChanged() {
	cfg := m.cfg().Updater
	autoCheck := cfg.AutoCheck
	feedURL := strings.TrimSpace(cfg.FeedURL)
	repo := strings.TrimSpace(cfg.GitHubRepo)
	channel := strings.TrimSpace(cfg.Channel)

	m.appUpdate.mu.Lock()
	changed := !m.appUpdate.schedInitialized ||
		m.appUpdate.schedAutoCheck != autoCheck ||
		m.appUpdate.schedFeedURL != feedURL ||
		m.appUpdate.schedGitHubRepo != repo ||
		m.appUpdate.schedChannel != channel
	wasEnabled := m.appUpdate.schedAutoCheck
	if changed {
		m.appUpdate.schedInitialized = true
		m.appUpdate.schedAutoCheck = autoCheck
		m.appUpdate.schedFeedURL = feedURL
		m.appUpdate.schedGitHubRepo = repo
		m.appUpdate.schedChannel = channel
		m.appUpdate.schedRescheduleCount++
	}
	m.appUpdate.mu.Unlock()
	if !changed {
		return
	}
	if !autoCheck {
		m.scheduleNextAutoUpdateCheck(updatePeriodicInterval)
		return
	}
	delay := updatePeriodicInterval
	if !wasEnabled || m.appUpdate.lastCheckedAt.IsZero() {
		delay = updateFirstCheckDelay
	} else if rem := updatePeriodicInterval - time.Since(m.appUpdate.lastCheckedAt); rem <= 0 {
		delay = updateFirstCheckDelay
	} else {
		delay = rem
	}
	m.scheduleNextAutoUpdateCheck(delay)
}

func (m *Controller) canAutoCheckUpdates() bool {
	if m.host == nil || m.isDemo() || m.host.IsDev() || m.host.DisableDesktop() {
		return false
	}
	cfg := m.cfg().Updater
	if !cfg.AutoCheck {
		return false
	}
	return strings.TrimSpace(cfg.FeedURL) != "" || strings.TrimSpace(cfg.GitHubRepo) != ""
}

func (m *Controller) scheduleNextAutoUpdateCheck(delay time.Duration) {
	m.appUpdate.mu.Lock()
	if m.appUpdate.schedTimer != nil {
		m.appUpdate.schedTimer.Stop()
		m.appUpdate.schedTimer = nil
	}
	if m.shutDown || !m.canAutoCheckUpdates() {
		m.appUpdate.mu.Unlock()
		return
	}
	if delay <= 0 {
		delay = updatePeriodicInterval
	}
	m.appUpdate.schedTimer = time.AfterFunc(delay, func() {
		m.updateUI(func() {
			if m.shutDown || !m.canAutoCheckUpdates() {
				return
			}
			if m.appUpdate.phase != host.AppUpdateReady && m.appUpdate.phase != host.AppUpdateDownloading && m.appUpdate.phase != host.AppUpdateApplying {
				m.CheckNow(false)
			}
			m.scheduleNextAutoUpdateCheck(updatePeriodicInterval)
		})
	})
	m.appUpdate.mu.Unlock()
}

func (m *Controller) emitAppUpdateState(notifyShell bool) {
	m.appUpdate.rev++
	m.settingsRev.Bump()
	m.modalRev.Bump()
	if notifyShell && m.host != nil && m.host.Events() != nil {
		uikitBump := m.appUpdate.phase != host.AppUpdateIdle
		if uikitBump || m.appUpdate.rev > 0 {
			latest := ""
			if m.appUpdate.result != nil {
				latest = strings.TrimPrefix(strings.TrimSpace(m.appUpdate.result.LatestVersion), "v")
			}
			uistore.Publish(m.host.Events(), host.AppUpdateStateChangedEvent{
				Phase:         m.appUpdate.phase,
				LatestVersion: latest,
				Percent:       m.appUpdate.percent,
			})
		}
	}
}

// Revision 返回更新状态单调修订号（供顶栏动态胶囊 O(1) 脏检测）。
func (m *Controller) Revision() uint64 {
	return m.appUpdate.rev
}

// Snapshot 返回当前应用更新状态机的只读快照。
func (m *Controller) Snapshot() host.AppUpdateSnapshot {
	cfg := m.cfg().Updater
	snap := host.AppUpdateSnapshot{
		Phase:            m.appUpdate.phase,
		CurrentVersion:   updater.DisplayVersion(),
		TotalBytes:       m.appUpdate.totalBytes,
		DownloadedBytes:  m.appUpdate.downloadedBytes,
		SpeedBytesPerSec: m.appUpdate.speedBps,
		Percent:          m.appUpdate.percent,
		IsDelta:          m.appUpdate.isDelta,
		Error:            m.appUpdate.errMsg,
		CheckedAt:        m.appUpdate.lastCheckedAt,
		CanAutoUpdate:    m.host != nil && !m.isDemo() && !m.host.IsDev(),
		IgnoredVersion:   strings.TrimPrefix(strings.TrimSpace(cfg.IgnoredVersion), "v"),
		ModalOpen:        m.appUpdate.modalOpen,
	}
	if snap.Phase == "" {
		snap.Phase = host.AppUpdateIdle
	}
	if m.appUpdate.result != nil {
		snap.LatestVersion = strings.TrimPrefix(strings.TrimSpace(m.appUpdate.result.LatestVersion), "v")
		if m.appUpdate.result.Release != nil {
			snap.Notes = strings.TrimSpace(m.appUpdate.result.Release.Notes)
			snap.PublishedAt = strings.TrimSpace(m.appUpdate.result.Release.PublishedAt)
			snap.FullSizeBytes = m.appUpdate.result.Release.PortableSizeBytes
		}
	}
	if m.appUpdate.plan != nil {
		snap.RequiresElevation = m.appUpdate.plan.RequiresElevation
		if snap.TotalBytes <= 0 {
			if m.appUpdate.plan.Delta != nil && m.appUpdate.plan.Delta.SizeBytes > 0 {
				snap.TotalBytes = m.appUpdate.plan.Delta.SizeBytes
				snap.IsDelta = true
			} else {
				snap.TotalBytes = m.appUpdate.plan.Full.SizeBytes
			}
		}
	}
	return snap
}

// OpenUpdateModal 打开「软件更新」浮窗；若尚未检查过且非演示/开发态，自动触发一次检查。
func (m *Controller) OpenUpdateModal() {
	m.appUpdate.modalOpen = true
	m.emitAppUpdateState(false)
	if m.appUpdate.phase == host.AppUpdateIdle && m.appUpdate.result == nil && m.host != nil && !m.host.IsDev() && !m.isDemo() {
		m.CheckNow(true)
	}
}

// CloseUpdateModal 关闭「软件更新」浮窗（应用替换期间禁止误关）。
func (m *Controller) CloseUpdateModal() {
	if m.appUpdate.phase == host.AppUpdateApplying {
		return
	}
	m.appUpdate.modalOpen = false
	m.emitAppUpdateState(false)
}

// IgnoreVersion 将指定版本记入跳过名单，后台不再提醒，直到更高版本发布或用户手动检查。
func (m *Controller) IgnoreVersion(version string) {
	v := strings.TrimPrefix(strings.TrimSpace(version), "v")
	if v == "" {
		return
	}
	m.CancelDownload()
	m.updateConfig(func(c *appcfg.Config) {
		c.Updater.IgnoredVersion = v
	})
	m.saveConfigAsync()
	m.appUpdate.phase = host.AppUpdateIdle
	m.appUpdate.stagedAppDir = ""
	m.appUpdate.stagedInstallerPath = ""
	m.appUpdate.modalOpen = false
	m.emitAppUpdateState(true)
}

// CancelDownload 取消当前正在进行的后台下载任务（递增任务代数令旧任务回调彻底失效，并保留 .part 供下次断点续传）。
func (m *Controller) CancelDownload() {
	m.appUpdate.mu.Lock()
	m.appUpdate.downloadSeq++
	cancel := m.appUpdate.cancelDownload
	m.appUpdate.cancelDownload = nil
	m.appUpdate.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if m.appUpdate.phase == host.AppUpdateDownloading {
		if m.appUpdate.result != nil && m.appUpdate.result.HasUpdate {
			m.appUpdate.phase = host.AppUpdateAvailable
		} else {
			m.appUpdate.phase = host.AppUpdateIdle
		}
		m.appUpdate.speedBps = 0
		m.emitAppUpdateState(true)
	}
}

// CheckNow 发起版本检查；userInitiated=false 表示启动/定时后台静默检查，不弹错误或无更新提示。
func (m *Controller) CheckNow(userInitiated bool) {
	if m.isDemo() {
		m.appUpdate.result = &updater.CheckResult{
			CurrentVersion: updater.BuildVersion,
			LatestVersion:  updater.BuildVersion,
			HasUpdate:      false,
			CheckedAt:      time.Now().UTC(),
		}
		m.appUpdate.lastCheckedAt = time.Now()
		m.appUpdate.phase = host.AppUpdateIdle
		m.appUpdate.errMsg = ""
		m.emitAppUpdateState(true)
		if userInitiated && !m.appUpdate.modalOpen {
			m.pushToast(
				i18n.T("t_demo_updater_latest_title"),
				i18n.Tf("t_settings_updater_current_version_desc", i18n.Args{"version": updater.DisplayVersion()}),
				"info",
			)
		}
		return
	}
	if m.host != nil && m.host.IsDev() {
		if userInitiated {
			m.appUpdate.errMsg = i18n.T("t_settings_updater_status_dev_disabled")
			m.emitAppUpdateState(false)
			if !m.appUpdate.modalOpen {
				m.pushToast(i18n.T("t_settings_updater_modal_title"), m.appUpdate.errMsg, "info")
			}
		}
		return
	}
	if m.appUpdate.phase == host.AppUpdateChecking || m.appUpdate.phase == host.AppUpdateDownloading || m.appUpdate.phase == host.AppUpdateApplying {
		return
	}
	cfg := m.cfg().Updater
	if strings.TrimSpace(cfg.FeedURL) == "" && strings.TrimSpace(cfg.GitHubRepo) == "" {
		if userInitiated {
			m.appUpdate.errMsg = i18n.T("t_settings_updater_no_source_err")
			m.appUpdate.phase = host.AppUpdateError
			m.emitAppUpdateState(true)
			if !m.appUpdate.modalOpen {
				m.pushToast(i18n.T("t_settings_updater_no_source_title"), m.appUpdate.errMsg, "warning")
			}
		}
		return
	}

	prevReadyVersion := ""
	if m.appUpdate.phase == host.AppUpdateReady && m.appUpdate.result != nil {
		prevReadyVersion = strings.TrimPrefix(strings.TrimSpace(m.appUpdate.result.LatestVersion), "v")
	}
	m.appUpdate.phase = host.AppUpdateChecking
	m.appUpdate.errMsg = ""
	m.emitAppUpdateState(userInitiated)

	dataRoot := ""
	mode := appcfg.DataModeInstalled
	if m.host != nil {
		layout := m.host.Layout()
		dataRoot = layout.Root
		if layout.Mode != "" {
			mode = layout.Mode
		}
	}
	exePath, _ := os.Executable()
	appDir := filepath.Dir(exePath)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		res, err := updater.CheckUpdate(ctx, cfg)
		var (
			plan    *updater.UpdatePlan
			planErr error
		)
		if err == nil && res.HasUpdate && res.Release != nil {
			p, perr := updater.SelectUpdatePlan(*res.Release, mode, updater.BuildVersion, appDir)
			if perr == nil {
				plan = &p
			} else {
				planErr = perr
			}
		}

		m.updateUI(func() {
			if m.shutDown {
				return
			}
			m.appUpdate.lastCheckedAt = time.Now()
			if err != nil {
				m.appUpdate.errMsg = i18n.FormatError(err)
				if prevReadyVersion != "" {
					m.appUpdate.phase = host.AppUpdateReady
				} else if userInitiated {
					m.appUpdate.phase = host.AppUpdateError
				} else {
					m.appUpdate.phase = host.AppUpdateIdle
				}
				m.emitAppUpdateState(true)
				if userInitiated && !m.appUpdate.modalOpen {
					m.pushToast(i18n.T("t_settings_updater_check_failed"), m.appUpdate.errMsg, "error")
				}
				return
			}

			cp := res
			m.appUpdate.result = &cp
			m.appUpdate.errMsg = ""

			if !res.HasUpdate || res.Release == nil {
				m.appUpdate.plan = nil
				m.appUpdate.phase = host.AppUpdateIdle
				m.emitAppUpdateState(true)
				if userInitiated && !m.appUpdate.modalOpen {
					m.pushToast(
						i18n.T("t_settings_updater_latest_title"),
						i18n.Tf("t_settings_updater_current_version_desc", i18n.Args{"version": updater.DisplayVersion()}),
						"info",
					)
				}
				return
			}

			latestVer := strings.TrimPrefix(strings.TrimSpace(res.LatestVersion), "v")
			// 后台静默检查跳过用户已忽略或上次启动崩溃自动回滚拉黑的版本
			if !userInitiated {
				if strings.EqualFold(strings.TrimPrefix(strings.TrimSpace(cfg.IgnoredVersion), "v"), latestVer) ||
					updater.IsRolledBackVersion(dataRoot, latestVer) {
					m.appUpdate.phase = host.AppUpdateIdle
					m.emitAppUpdateState(false)
					return
				}
			}

			if planErr != nil || plan == nil {
				m.appUpdate.errMsg = i18n.FormatError(planErr)
				m.appUpdate.phase = host.AppUpdateError
				m.emitAppUpdateState(true)
				return
			}
			m.appUpdate.plan = plan

			// 若此前已经为同一版本下载校验就绪，直接保持 Ready 态
			if prevReadyVersion == latestVer && (m.appUpdate.stagedAppDir != "" || m.appUpdate.stagedInstallerPath != "") {
				m.appUpdate.phase = host.AppUpdateReady
				m.emitAppUpdateState(true)
				return
			}

			m.appUpdate.stagedAppDir = ""
			m.appUpdate.stagedInstallerPath = ""
			m.appUpdate.downloadedBytes = 0
			m.appUpdate.percent = 0
			m.appUpdate.speedBps = 0
			m.appUpdate.isDelta = plan.Delta != nil
			if plan.Delta != nil {
				m.appUpdate.totalBytes = plan.Delta.SizeBytes
			} else {
				m.appUpdate.totalBytes = plan.Full.SizeBytes
			}
			m.appUpdate.phase = host.AppUpdateAvailable
			m.emitAppUpdateState(true)

			// VS Code / Cursor 模式：默认在后台自动静默下载并校验，下载完毕再高亮提示重启更新
			if cfg.EffectiveAutoDownload() {
				m.StartDownload()
				return
			}

			if m.appUpdate.availNotifiedVersion != latestVer {
				m.appUpdate.availNotifiedVersion = latestVer
				m.pushToast(
					i18n.Tf("t_settings_updater_found_title", i18n.Args{"version": latestVer}),
					i18n.T("t_settings_updater_status_available"),
					"info",
				)
			}
		})
	}()
}

// StartDownload 在后台异步下载并校验新版本（差分优先、失败自动回退全量 ZIP，已校验缓存零流量复用）。
func (m *Controller) StartDownload() {
	if m.isDemo() || m.host == nil || m.host.IsDev() {
		return
	}
	if m.appUpdate.phase == host.AppUpdateDownloading || m.appUpdate.phase == host.AppUpdateApplying {
		return
	}
	if m.appUpdate.result == nil || m.appUpdate.result.Release == nil || m.appUpdate.plan == nil {
		m.CheckNow(true)
		return
	}

	plan := *m.appUpdate.plan
	targetVer := plan.TargetVersion
	layout := m.host.Layout()
	stageBase := strings.TrimSpace(layout.TempDir)
	if stageBase == "" {
		stageBase = layout.LogsDir
	}
	exePath, err := os.Executable()
	if err != nil {
		m.appUpdate.errMsg = i18n.FormatError(err)
		m.appUpdate.phase = host.AppUpdateError
		m.emitAppUpdateState(true)
		return
	}
	appDir := filepath.Dir(exePath)

	ctx, cancel := context.WithCancel(context.Background())
	myDone := make(chan struct{})
	m.appUpdate.mu.Lock()
	if m.appUpdate.cancelDownload != nil {
		m.appUpdate.cancelDownload()
	}
	if m.appUpdate.downloadCacheSem == nil {
		m.appUpdate.downloadCacheSem = make(chan struct{}, 1)
	}
	cacheSem := m.appUpdate.downloadCacheSem
	m.appUpdate.downloadSeq++
	seq := m.appUpdate.downloadSeq
	m.appUpdate.cancelDownload = cancel
	m.appUpdate.downloadDone = myDone
	m.appUpdate.mu.Unlock()

	// 下载包缓存按版本共享以支持 Range 断点续传（且后台等待 prevDone 串行化，彻底消除缓存文件并发冲突）；
	// 解压/差分输出目录按 seq 彻底隔离。
	cacheDir := filepath.Join(stageBase, "update_cache_"+targetVer)
	runStageRoot := filepath.Join(stageBase, fmt.Sprintf("update_stage_%s_%d", targetVer, seq))

	m.appUpdate.phase = host.AppUpdateDownloading
	m.appUpdate.errMsg = ""
	m.appUpdate.downloadedBytes = 0
	m.appUpdate.percent = 0
	m.appUpdate.speedBps = 0
	m.appUpdate.isDelta = plan.Delta != nil
	if plan.Delta != nil {
		m.appUpdate.totalBytes = plan.Delta.SizeBytes
	} else {
		m.appUpdate.totalBytes = plan.Full.SizeBytes
	}
	m.emitAppUpdateState(true)

	pubKey := updater.BuildUpdatePublicKey
	// isUIStale 仅核对代数 seq 与 shutDown（绝不检查 ctx.Err()！），
	// 防止工作协程发出异步 Window.Update 后立刻 defer cancel() 导致真实界面误判完成/错误回调过期。
	isUIStale := func() bool {
		if m.shutDown {
			return true
		}
		m.appUpdate.mu.Lock()
		cur := m.appUpdate.downloadSeq
		m.appUpdate.mu.Unlock()
		return cur != seq
	}
	isWorkCanceled := func() bool {
		return ctx.Err() != nil || isUIStale()
	}

	go func() {
		defer func() {
			m.appUpdate.mu.Lock()
			// 仅当当前任务仍是最新代数时才清空 cancelDownload，绝不误清新任务的取消句柄
			if m.appUpdate.downloadSeq == seq {
				m.appUpdate.cancelDownload = nil
			}
			m.appUpdate.mu.Unlock()
			cancel()
			close(myDone)
		}()

		// 独占下载缓存信号量（容量 1）：无论用户连续取消多少次（A->取消->B->取消->C），
		// 后续任务都必须等正在触碰 cacheDir 的最早活跃任务真正退出并释放信号量后才能开始网络与缓存 I/O！
		select {
		case cacheSem <- struct{}{}:
			defer func() { <-cacheSem }()
		case <-ctx.Done():
			return
		}
		if hook := m.appUpdate.testAfterCacheAcquired; hook != nil {
			hook(seq)
		}
		if isWorkCanceled() {
			return
		}

		if err := updater.EnsureOwnedStageDir(cacheDir, targetVer); err != nil {
			if !isWorkCanceled() {
				m.updateUI(func() {
					if isUIStale() {
						return
					}
					m.appUpdate.phase = host.AppUpdateError
					m.appUpdate.errMsg = i18n.FormatError(err)
					m.emitAppUpdateState(true)
				})
			}
			return
		}
		if err := updater.EnsureOwnedStageDir(runStageRoot, targetVer); err != nil {
			if !isWorkCanceled() {
				m.updateUI(func() {
					if isUIStale() {
						return
					}
					m.appUpdate.phase = host.AppUpdateError
					m.appUpdate.errMsg = i18n.FormatError(err)
					m.emitAppUpdateState(true)
				})
			}
			return
		}

		var (
			lastUIAt    time.Time
			lastPct     = -1
			lastBytes   int64
			lastSpeedAt = time.Now()
			emaSpeed    float64
		)
		reportProgress := func(got, total int64, isDelta bool) {
			if isWorkCanceled() {
				return
			}
			now := time.Now()
			if total > 0 && got < total && !lastUIAt.IsZero() && now.Sub(lastUIAt) < 150*time.Millisecond {
				return
			}
			if dt := now.Sub(lastSpeedAt).Seconds(); dt >= 0.25 && got >= lastBytes {
				inst := float64(got-lastBytes) / dt
				if emaSpeed <= 0 {
					emaSpeed = inst
				} else {
					emaSpeed = emaSpeed*0.65 + inst*0.35
				}
				lastBytes = got
				lastSpeedAt = now
			}
			pct := 0
			if total > 0 {
				pct = int(min(100, max(0, (got*100)/total)))
			}
			lastUIAt = now
			notifyShell := pct != lastPct && (pct == 0 || pct == 100 || pct-lastPct >= 2)
			if notifyShell {
				lastPct = pct
			}
			speedCopy := emaSpeed
			m.updateUI(func() {
				if isUIStale() || m.appUpdate.phase != host.AppUpdateDownloading {
					return
				}
				m.appUpdate.downloadedBytes = got
				if total > 0 {
					m.appUpdate.totalBytes = total
				}
				m.appUpdate.percent = pct
				m.appUpdate.speedBps = speedCopy
				m.appUpdate.isDelta = isDelta
				m.emitAppUpdateState(notifyShell)
			})
		}

		var (
			stagedAppDir        string
			stagedArchivePath   string
			stagedArchiveKind   string
			stagedArchiveSHA256 string
			stagedArchiveSig    string
			stagedInstallerPath string
			usedDelta           bool
		)

		// 1. 若支持原地热替换且有匹配的 bsdiff+zstd 增量补丁，优先下载并本地还原校验
		if plan.InPlace && plan.Delta != nil {
			deltaPath := filepath.Join(cacheDir, fmt.Sprintf("agent_deck_v%s_to_v%s.delta", strings.TrimPrefix(updater.BuildVersion, "v"), targetVer))
			_, derr := updater.DownloadAndVerifySigned(ctx, updater.DownloadSignedOptions{
				URL:            plan.Delta.URL,
				ExpectedSHA256: plan.Delta.SHA256,
				SignatureB64:   plan.Delta.Signature,
				PublicKeyB64:   pubKey,
				TargetVersion:  targetVer,
				AssetKind:      "delta",
				FromVersion:    updater.BuildVersion,
				DestPath:       deltaPath,
			}, func(got, total int64) {
				if total <= 0 {
					total = plan.Delta.SizeBytes
				}
				reportProgress(got, total, true)
			})
			if derr == nil {
				if plan.RequiresElevation {
					// 只读目录由提权助手在管理员私有目录重新验签并应用差分，避免重复解压；但仍提前验证差分可还原？
					// 先做本地还原预检确保差分与当前目录兼容，真正提权安装时提权助手仍从原始 deltaPath 重新验签还原。
					dir, aerr := updater.PrepareStagedAppFromDeltaContext(ctx, deltaPath, updater.BuildVersion, targetVer, appDir, runStageRoot)
					if aerr == nil {
						stagedAppDir = dir
						stagedArchivePath = deltaPath
						stagedArchiveKind = "delta"
						stagedArchiveSHA256 = plan.Delta.SHA256
						stagedArchiveSig = plan.Delta.Signature
						usedDelta = true
					} else if isWorkCanceled() {
						_ = os.RemoveAll(runStageRoot)
						return
					} else {
						applog.L("updater").Warn("delta preflight failed, falling back to full portable package", "version", targetVer, "error", aerr)
					}
				} else {
					dir, aerr := updater.PrepareStagedAppFromDeltaContext(ctx, deltaPath, updater.BuildVersion, targetVer, appDir, runStageRoot)
					if aerr == nil {
						stagedAppDir = dir
						stagedArchivePath = deltaPath
						stagedArchiveKind = "delta"
						stagedArchiveSHA256 = plan.Delta.SHA256
						stagedArchiveSig = plan.Delta.Signature
						usedDelta = true
					} else if isWorkCanceled() {
						_ = os.RemoveAll(runStageRoot)
						return
					} else {
						applog.L("updater").Warn("delta apply failed, falling back to full portable package", "version", targetVer, "error", aerr)
					}
				}
			} else if isWorkCanceled() {
				_ = os.RemoveAll(runStageRoot)
				return
			} else {
				applog.L("updater").Warn("delta download failed, falling back to full portable package", "version", targetVer, "error", derr)
			}
		}

		// 2. 全量包下载与校验（无差分或差分失败自动无感回退）
		if stagedAppDir == "" && stagedInstallerPath == "" {
			lastBytes = 0
			lastSpeedAt = time.Now()
			emaSpeed = 0
			lastPct = -1

			ext := ".zip"
			if plan.Full.Kind == "installer" {
				ext = ".exe"
			}
			fullPath := filepath.Join(cacheDir, "agent_deck_update"+ext)
			_, ferr := updater.DownloadAndVerifySigned(ctx, updater.DownloadSignedOptions{
				URL:            plan.Full.URL,
				ExpectedSHA256: plan.Full.SHA256,
				SignatureB64:   plan.Full.Signature,
				PublicKeyB64:   pubKey,
				TargetVersion:  targetVer,
				AssetKind:      plan.Full.Kind,
				DestPath:       fullPath,
			}, func(got, total int64) {
				if total <= 0 {
					total = plan.Full.SizeBytes
				}
				reportProgress(got, total, false)
			})
			if ferr != nil {
				if isWorkCanceled() {
					_ = os.RemoveAll(runStageRoot)
					return
				}
				m.updateUI(func() {
					if isUIStale() {
						return
					}
					m.appUpdate.phase = host.AppUpdateError
					m.appUpdate.errMsg = i18n.FormatError(ferr)
					m.appUpdate.speedBps = 0
					m.emitAppUpdateState(true)
				})
				return
			}

			if plan.InPlace {
				dir, zerr := updater.PrepareStagedAppFromZipContext(ctx, fullPath, runStageRoot, targetVer)
				if zerr != nil {
					if isWorkCanceled() {
						_ = os.RemoveAll(runStageRoot)
						return
					}
					m.updateUI(func() {
						if isUIStale() {
							return
						}
						m.appUpdate.phase = host.AppUpdateError
						m.appUpdate.errMsg = i18n.FormatError(zerr)
						m.emitAppUpdateState(true)
					})
					return
				}
				stagedAppDir = dir
				stagedArchivePath = fullPath
				stagedArchiveKind = "portable"
				stagedArchiveSHA256 = plan.Full.SHA256
				stagedArchiveSig = plan.Full.Signature
			} else {
				stagedInstallerPath = fullPath
				stagedArchivePath = fullPath
				stagedArchiveKind = "installer"
				stagedArchiveSHA256 = plan.Full.SHA256
				stagedArchiveSig = plan.Full.Signature
			}
		}

		if isWorkCanceled() {
			_ = os.RemoveAll(runStageRoot)
			return
		}

		m.updateUI(func() {
			if isUIStale() {
				_ = os.RemoveAll(runStageRoot)
				return
			}
			m.appUpdate.stagedAppDir = stagedAppDir
			m.appUpdate.stagedArchivePath = stagedArchivePath
			m.appUpdate.stagedArchiveKind = stagedArchiveKind
			m.appUpdate.stagedArchiveSHA256 = stagedArchiveSHA256
			m.appUpdate.stagedArchiveSig = stagedArchiveSig
			m.appUpdate.stagedInstallerPath = stagedInstallerPath
			m.appUpdate.isDelta = usedDelta
			m.appUpdate.percent = 100
			m.appUpdate.speedBps = 0
			m.appUpdate.errMsg = ""
			m.appUpdate.phase = host.AppUpdateReady
			m.emitAppUpdateState(true)

			if m.appUpdate.readyNotifiedVersion != targetVer {
				m.appUpdate.readyNotifiedVersion = targetVer
				title := i18n.Tf("t_settings_updater_ready_title", i18n.Args{"version": targetVer})
				desc := i18n.T("t_settings_updater_ready_desc")
				m.pushToast(title, desc, "success")
				if m.host != nil {
					m.host.Notify(host.NotificationSpec{
						ID:          "updater-ready-v" + targetVer,
						Category:    "system",
						Level:       "success",
						Title:       title,
						Body:        desc,
						ActionLabel: i18n.T("t_settings_updater_restart_now"),
						OnClick:     func() { m.OpenUpdateModal() },
					})
				}
			}
		})
	}()
}

// ApplyAndRestart 在用户主动确认后执行备份、纯 Go 文件级原地热替换（或只读目录 UAC 安装包）并安全重启应用。
func (m *Controller) ApplyAndRestart() {
	if m.isDemo() {
		m.pushToast(i18n.T("t_demo_mode_title"), i18n.T("t_demo_updater_apply_desc"), "info")
		return
	}
	if m.host == nil || m.appUpdate.phase == host.AppUpdateApplying {
		return
	}
	if m.appUpdate.phase != host.AppUpdateReady || m.appUpdate.plan == nil {
		m.StartDownload()
		return
	}

	plan := *m.appUpdate.plan
	targetVer := plan.TargetVersion
	stagedAppDir := m.appUpdate.stagedAppDir
	stagedArchivePath := m.appUpdate.stagedArchivePath
	stagedArchiveKind := m.appUpdate.stagedArchiveKind
	stagedArchiveSHA := m.appUpdate.stagedArchiveSHA256
	stagedArchiveSig := m.appUpdate.stagedArchiveSig
	stagedInstaller := m.appUpdate.stagedInstallerPath
	exePath, err := os.Executable()
	if err != nil {
		m.pushToast(i18n.T("t_settings_updater_locate_exe_failed"), i18n.FormatError(err), "error")
		return
	}
	appDir := filepath.Dir(exePath)
	workDir, _ := os.Getwd()
	if strings.TrimSpace(workDir) == "" {
		workDir = appDir
	}
	layout := m.host.Layout()
	launchArgs := updater.FilterRestartArgs(os.Args[1:])
	if layout.Mode == appcfg.DataModeCustom {
		launchArgs = updater.BindRestartDataDir(launchArgs, layout.Root)
	}
	logPath := filepath.Join(layout.LogsDir, "updater.log")
	hub := m.host.Hub()
	backupBefore := m.cfg().Updater.BackupBeforeUpgrade

	m.appUpdate.phase = host.AppUpdateApplying
	m.appUpdate.errMsg = ""
	m.emitAppUpdateState(true)

	// 若同一目标版本已在磁盘完成原地热替换（例如此前被未保存文件弹窗拦截后用户点击取消），
	// 直接重新登记退出后拉起新版与独立看门狗，绝不二次覆盖 .update_previous 回滚备份。
	if plan.InPlace && !plan.RequiresElevation && m.appUpdate.appliedVersion != "" && m.appUpdate.appliedVersion == targetVer {
		updater.ScheduleRelaunchWithWatchdog(exePath, workDir, layout.Root, updater.BuildVersion, targetVer, launchArgs)
		m.appUpdate.phase = host.AppUpdateReady
		m.emitAppUpdateState(true)
		m.pushToast(i18n.T("t_settings_updater_restarting_title"), i18n.T("t_settings_updater_restarting_desc"), "success")
		if m.host != nil {
			m.host.RequestQuitForRelaunch()
		}
		return
	}

	m.appUpdate.mu.Lock()
	m.appUpdate.applyingInFlight = true
	m.appUpdate.mu.Unlock()

	go func() {
		clearInFlight := func() {
			m.appUpdate.mu.Lock()
			m.appUpdate.applyingInFlight = false
			m.appUpdate.mu.Unlock()
		}
		if backupBefore && hub != nil {
			reason := fmt.Sprintf("pre_update_to_v%s", targetVer)
			if _, berr := hub.CreateBackup(reason); berr != nil {
				clearInFlight()
				m.updateUI(func() {
					m.appUpdate.phase = host.AppUpdateReady
					m.appUpdate.errMsg = i18n.Tf("t_settings_updater_pre_backup_failed", i18n.Args{"err": i18n.FormatError(berr)})
					m.emitAppUpdateState(true)
					m.pushToast(i18n.T("t_settings_updater_aborted_title"), m.appUpdate.errMsg, "error")
				})
				return
			}
		}

		// 路径 1（主流：便携版、默认当前用户安装版及只读目录统一原位替换，零 PowerShell 依赖）
		if plan.InPlace && stagedAppDir != "" {
			if plan.RequiresElevation {
				// 只读目录（如 Program Files 或只读便携目录）：先准备两阶段 Commit/Cancel 交接文件，
				// 通过 UAC 仅传递原始归档路径 + SHA256 + Ed25519 签名（绝不信任普通用户解压目录）
				handoffFile, herr := updater.PrepareElevatedHandoff(layout.Root)
				if herr != nil {
					clearInFlight()
					m.updateUI(func() {
						m.appUpdate.phase = host.AppUpdateReady
						m.appUpdate.errMsg = i18n.FormatError(herr)
						m.emitAppUpdateState(true)
						m.pushToast(i18n.T("t_settings_updater_launch_failed"), m.appUpdate.errMsg, "error")
					})
					return
				}
				err := updater.LaunchElevatedInPlaceApply(exePath, updater.ElevatedApplyOptions{
					ArchivePath:     stagedArchivePath,
					ArchiveKind:     stagedArchiveKind,
					ExpectedSHA256:  stagedArchiveSHA,
					SignatureB64:    stagedArchiveSig,
					TargetAppDir:    appDir,
					FromVersion:     updater.BuildVersion,
					ToVersion:       targetVer,
					DataDir:         layout.Root,
					LogPath:         logPath,
					RelaunchExe:     exePath,
					RelaunchWorkDir: workDir,
					LaunchArgs:      launchArgs,
					ParentPID:       os.Getpid(),
					HandoffFile:     handoffFile,
				})
				clearInFlight()
				if err != nil {
					updater.CancelElevatedHandoff()
					m.updateUI(func() {
						m.appUpdate.phase = host.AppUpdateReady
						m.appUpdate.errMsg = i18n.FormatError(err)
						m.emitAppUpdateState(true)
						m.pushToast(i18n.T("t_settings_updater_launch_failed"), m.appUpdate.errMsg, "error")
					})
					return
				}
				m.updateUI(func() {
					m.appUpdate.phase = host.AppUpdateReady
					m.emitAppUpdateState(true)
					m.pushToast(i18n.T("t_settings_updater_restarting_title"), i18n.T("t_settings_updater_restarting_desc"), "success")
					if m.host != nil {
						m.host.RequestQuitForRelaunch()
					}
				})
				return
			}

			// 可写目录优先采用「父进程退出后独立旧版副本助手」模式（--updater-apply）：
			// 父进程退出卸载主 EXE 与全部 DLL 后，助手用 MoveFileExW(MOVEFILE_REPLACE_EXISTING) 单步零空窗覆盖，
			// 且助手在替换前已存活并先拿到目录更新锁再放父退出，彻底消除主 EXE 缺位、DLL 占锁与并发抢跑。
			if tmpDir := strings.TrimSpace(layout.TempDir); tmpDir != "" {
				if handoffFile, herr := updater.PrepareElevatedHandoff(layout.Root); herr == nil {
					if lerr := updater.LaunchLocalInPlaceApply(exePath, tmpDir, updater.LocalApplyOptions{
						StagedAppDir:    stagedAppDir,
						TargetAppDir:    appDir,
						FromVersion:     updater.BuildVersion,
						ToVersion:       targetVer,
						DataDir:         layout.Root,
						LogPath:         logPath,
						RelaunchExe:     exePath,
						RelaunchWorkDir: workDir,
						LaunchArgs:      launchArgs,
						ParentPID:       os.Getpid(),
						HandoffFile:     handoffFile,
					}); lerr == nil {
						clearInFlight()
						m.updateUI(func() {
							m.appUpdate.phase = host.AppUpdateReady
							m.emitAppUpdateState(true)
							m.pushToast(i18n.T("t_settings_updater_restarting_title"), i18n.T("t_settings_updater_restarting_desc"), "success")
							if m.host != nil {
								m.host.RequestQuitForRelaunch()
							}
						})
						return
					}
					updater.CancelElevatedHandoff()
				}
			}

			// 兜底：若无法创建临时辅助进程，退回同进程原地热替换（内置预布恢复守卫 --updater-apply-guard）
			if _, aerr := updater.ApplyInPlaceWithOptions(stagedAppDir, appDir, updater.BuildVersion, targetVer, logPath, updater.InPlaceOptions{
				DataDir: layout.Root,
			}); aerr != nil {
				clearInFlight()
				m.updateUI(func() {
					m.appUpdate.phase = host.AppUpdateError
					m.appUpdate.errMsg = i18n.FormatError(aerr)
					m.emitAppUpdateState(true)
					m.pushToast(i18n.T("t_settings_updater_launch_failed"), m.appUpdate.errMsg, "error")
				})
				return
			}
			clearInFlight()
			// 登记在全部数据库与单实例锁释放完成后拉起原位新版进程，并启动由健康旧版托管的独立看门狗
			updater.ScheduleRelaunchWithWatchdog(exePath, workDir, layout.Root, updater.BuildVersion, targetVer, launchArgs)
			m.updateUI(func() {
				m.appUpdate.appliedVersion = targetVer
				// 恢复为 Ready 态：若本次退出被未保存草稿拦截并取消，用户仍可关闭弹窗或保存后再次点击秒重启
				m.appUpdate.phase = host.AppUpdateReady
				m.emitAppUpdateState(true)
				m.pushToast(i18n.T("t_settings_updater_restarting_title"), i18n.T("t_settings_updater_restarting_desc"), "success")
				if m.host != nil {
					m.host.RequestQuitForRelaunch()
				}
			})
			return
		}

		// 路径 2（仅安装包可用时兜底）：提权助手校验 SHA256+签名后按 NSIS "/S /D=<origDir>" 覆盖原目录并严格降权重启
		if stagedInstaller != "" {
			if plan.RequiresElevation {
				handoffFile, herr := updater.PrepareElevatedHandoff(layout.Root)
				if herr != nil {
					clearInFlight()
					m.updateUI(func() {
						m.appUpdate.phase = host.AppUpdateReady
						m.appUpdate.errMsg = i18n.FormatError(herr)
						m.emitAppUpdateState(true)
						m.pushToast(i18n.T("t_settings_updater_launch_failed"), m.appUpdate.errMsg, "error")
					})
					return
				}
				err := updater.LaunchElevatedInstallerWithRelaunch(exePath, updater.ElevatedInstallerOptions{
					InstallerPath:   stagedInstaller,
					ExpectedSHA256:  stagedArchiveSHA,
					SignatureB64:    stagedArchiveSig,
					ToVersion:       targetVer,
					TargetAppDir:    appDir,
					DataDir:         layout.Root,
					LogPath:         logPath,
					RelaunchExe:     exePath,
					RelaunchWorkDir: workDir,
					LaunchArgs:      launchArgs,
					ParentPID:       os.Getpid(),
					HandoffFile:     handoffFile,
				})
				if err != nil {
					updater.CancelElevatedHandoff()
					clearInFlight()
					m.updateUI(func() {
						m.appUpdate.phase = host.AppUpdateReady
						m.appUpdate.errMsg = i18n.FormatError(err)
						m.emitAppUpdateState(true)
						m.pushToast(i18n.T("t_settings_updater_launch_failed"), m.appUpdate.errMsg, "error")
					})
					return
				}
			} else {
				stageRoot := filepath.Dir(stagedInstaller)
				scriptPath, serr := updater.PrepareApplyScript("installer", stagedInstaller, exePath, stageRoot)
				if serr != nil {
					clearInFlight()
					m.updateUI(func() {
						m.appUpdate.phase = host.AppUpdateError
						m.appUpdate.errMsg = i18n.FormatError(serr)
						m.emitAppUpdateState(true)
						m.pushToast(i18n.T("t_settings_updater_script_failed"), m.appUpdate.errMsg, "error")
					})
					return
				}
				if lerr := updater.LaunchApplyScript(scriptPath); lerr != nil {
					clearInFlight()
					m.updateUI(func() {
						m.appUpdate.phase = host.AppUpdateError
						m.appUpdate.errMsg = i18n.FormatError(lerr)
						m.emitAppUpdateState(true)
						m.pushToast(i18n.T("t_settings_updater_launch_failed"), m.appUpdate.errMsg, "error")
					})
					return
				}
			}
			clearInFlight()
			m.updateUI(func() {
				m.appUpdate.phase = host.AppUpdateReady
				m.emitAppUpdateState(true)
				m.pushToast(i18n.T("t_settings_updater_restarting_title"), i18n.T("t_settings_updater_restarting_desc"), "success")
				if m.host != nil {
					m.host.RequestQuitForRelaunch()
				}
			})
			return
		}
		clearInFlight()
	}()
}

// QuitBlockerForUpdate 在文件级原地热替换尚未落盘前阻塞退出，避免半途截断二进制替换。
func (m *Controller) QuitBlockerForUpdate() *host.QuitBlocker {
	m.appUpdate.mu.Lock()
	inFlight := m.appUpdate.applyingInFlight
	m.appUpdate.mu.Unlock()
	if !inFlight {
		return nil
	}
	return &host.QuitBlocker{
		ModuleID: host.ModuleSettings,
		Reason:   i18n.T("t_settings_updater_status_applying"),
		WaitOnly: true,
	}
}

// AwakeActivityReason 在下载或替换更新期间向智能防休眠报告活跃任务，避免下载途中电脑休眠中断。
func (m *Controller) AwakeActivityReason() (bool, string) {
	if m.appUpdate.phase == host.AppUpdateDownloading || m.appUpdate.phase == host.AppUpdateApplying {
		return true, "t_settings_updater_modal_title"
	}
	return false, ""
}
