package ui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"agent_deck/internal/core/buildinfo"
	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/core/updater"
	registry "agent_deck/internal/drivers/agents"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/syspower"
	"agent_deck/internal/kit/uistore"
	syncbundle "agent_deck/internal/modules/settings/sync_bundle"
	"github.com/egoist/mygo/ui"
)

// runtimeUsageSnapshot 保存按需采集的轻量本进程内存与协程快照（仅打开存储页或点击刷新时采集，不做帧级轮询）
type runtimeUsageSnapshot struct {
	HeapAllocBytes uint64
	SysBytes       uint64
	Goroutines     int
	CollectedAt    time.Time
}

func captureRuntimeUsage() runtimeUsageSnapshot {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return runtimeUsageSnapshot{
		HeapAllocBytes: ms.HeapAlloc,
		SysBytes:       ms.Sys,
		Goroutines:     runtime.NumGoroutine(),
		CollectedAt:    time.Now(),
	}
}

// BackupVerifyState 缓存某次历史备份包的 SHA256 完整性校验结果
type BackupVerifyState struct {
	CheckedAt time.Time
	OK        bool
	ErrMsg    string
}

// HistorySnapStatus 缓存变更记录对应快照文件的异步核验结果，避免渲染循环同步 os.Stat
type HistorySnapStatus struct {
	Ready      bool
	Exists     bool
	CheckedAt  time.Time
	SizeBytes  int64
	HasBase    bool
	BasePath   string
	BaseTime   time.Time
	FileExists bool
}

// aboutUIState 保存关于页的运行时状态与依赖列表筛选条件
type aboutUIState struct {
	SnapshotLoaded bool
	Snapshot       buildinfo.Snapshot
	ExeHashLoading bool
	ExeHashLoaded  bool
	DepSearch      string
	DepScope       string // "all" | "direct" | "indirect"
	UpdatedAt      time.Time
}

// syncBundleUIState 保存跨机加密配置迁移包与 WebDAV 同步状态
type syncBundleUIState struct {
	ExportPassphrase     string
	ExportIncludeSecrets bool
	ExportBusy           bool
	ExportLastPath       string
	ExportLastSize       int64
	ExportLastErr        string

	ImportFilePath      string
	ImportPassphrase    string
	ImportBusy          bool
	ImportErr           string
	ImportRawBlob       []byte
	ImportBlobOrigin    string // "" | "file" | "webdav"
	ImportBlobPath      string
	ImportSummary       *syncbundle.BundleSummary
	ImportPayload       *syncbundle.BundlePayload
	ImportOpts          syncbundle.ImportOptions
	ImportApplying      bool
	ImportLastReport    *syncbundle.ApplyReport
	ImportConfirmNotice string
	ImportInspectGen    uint64
	ImportInspectCancel context.CancelFunc
	ImportPullActive    bool
	importOpenFn        func([]byte, string) (syncbundle.BundlePayload, error)

	WebDAVPassword       string
	WebDAVPasswordLoaded bool
	WebDAVPasswordDirty  bool
	WebDAVBusy           bool
	WebDAVStatus         string
	WebDAVStatusOK       bool
	WebDAVLastProbe      *syncbundle.WebDAVProbeResult
	WebDAVLastETag       string
}

func (sb *syncBundleUIState) cancelInFlightImportInspect() {
	sb.ImportInspectGen++
	if sb.ImportInspectCancel != nil {
		sb.ImportInspectCancel()
		sb.ImportInspectCancel = nil
	}
	sb.ImportBusy = false
	if sb.ImportPullActive {
		sb.ImportPullActive = false
		sb.WebDAVBusy = false
	}
}

func (sb *syncBundleUIState) clearImportPreview() {
	sb.cancelInFlightImportInspect()
	sb.ImportRawBlob = nil
	sb.ImportBlobOrigin = ""
	sb.ImportBlobPath = ""
	sb.ImportPayload = nil
	sb.ImportSummary = nil
	sb.ImportErr = ""
}

func (m *Controller) onImportFilePathChanged() {
	m.syncBundle.clearImportPreview()
	m.syncBundleModalOpen = false
}

type roleOption struct {
	ID       string
	TitleKey string
	DescKey  string
	TagKey   string
	Icon     *ui.SVG
}

var allUserRoles = []roleOption{
	{
		ID:       "ai_coder",
		TitleKey: "t_role_ai_coder_title",
		DescKey:  "t_role_ai_coder_desc",
		Icon:     uikit.IconCode,
	},
	{
		ID:       "config_manager",
		TitleKey: "t_role_config_manager_title",
		DescKey:  "t_role_config_manager_desc",
		Icon:     uikit.IconSliders,
	},
	{
		ID:       "devops_ssh",
		TitleKey: "t_role_devops_ssh_title",
		DescKey:  "t_role_devops_ssh_desc",
		Icon:     uikit.IconSSH,
	},
	{
		ID:       "explorer",
		TitleKey: "t_role_explorer_title",
		DescKey:  "t_role_explorer_desc",
		Icon:     uikit.IconSparkle,
	},
}

func (m *Controller) cfg() appcfg.Config {
	if m.host == nil {
		return appcfg.DefaultConfig()
	}
	return m.host.Config()
}

func (m *Controller) updateConfig(fn func(*appcfg.Config)) {
	if m.host == nil || fn == nil {
		return
	}
	m.host.UpdateConfig(fn)
	if m.host.Events() != nil {
		uistore.Publish(m.host.Events(), host.ConfigChangedEvent{Reason: "settings"})
	}
}

func (m *Controller) saveConfigAsync() {
	if m.host != nil {
		m.host.SaveConfigAsync()
	}
}

func (m *Controller) updateUI(fn func()) {
	if fn == nil {
		return
	}
	if m.host != nil {
		m.host.UpdateUI(func() {
			fn()
			m.bumpAllScoped()
		})
		return
	}
	fn()
	m.bumpAllScoped()
}

func (m *Controller) pushToast(title, body, level string) {
	if m.host == nil {
		return
	}
	m.host.Toast(host.ToastSpec{Title: title, Description: body, Kind: level})
}

func (m *Controller) copyToClipboard(label, value string) {
	if m.host != nil {
		m.host.CopyToClipboard(value)
	}
	m.pushToast(i18n.T("t_common_copied"), label, "success")
}

func (m *Controller) trackFeature(cat telemetry.EventCategory, targetID, module string, meta map[string]string) {
	if m.host != nil {
		props := make(map[string]any, len(meta))
		for k, v := range meta {
			props[k] = v
		}
		m.host.TrackFeature(string(cat), targetID, module, props)
		if !m.ownsTelemetry {
			return
		}
	}
	if m.telemetry != nil {
		m.telemetry.Track(cat, targetID, module, meta)
	}
}

func (m *Controller) isDemo() bool {
	return m.host != nil && m.host.IsDemo()
}

func (m *Controller) disableDesktop() bool {
	return m.host == nil || m.host.DisableDesktop()
}

func (m *Controller) effectiveLocale() string {
	if m.host != nil {
		if loc := strings.TrimSpace(m.host.EffectiveLocale()); loc != "" {
			return loc
		}
	}
	return i18n.Active()
}

func (m *Controller) timeZoneBadge(t time.Time) string {
	cfg := m.cfg()
	return uikit.TimeZoneBadge(t, cfg.EffectiveLocation(), cfg.NormalizedTimeZone())
}

func (m *Controller) formatDateTimeWithTZ(t time.Time) string {
	cfg := m.cfg()
	return uikit.FormatDateTimeWithTZ(t, cfg.EffectiveLocation(), cfg.NormalizedTimeZone())
}

func (m *Controller) formatDateTime(t time.Time) string {
	cfg := m.cfg()
	return uikit.FormatDateTime(t, cfg.EffectiveLocation())
}

func (m *Controller) effectiveFileIconPack() uikit.FileIconPackID {
	return uikit.ParseFileIconPack(m.cfg().NormalizedFileIconTheme())
}

// =========================================================================
// 常规设置：窗口大小、语言、布局、角色、自启与防休眠
// =========================================================================

func (m *Controller) syncWindowSizeInputs() {
	cfg := m.cfg()
	m.winWidthInput = strconv.Itoa(cfg.EffectiveWindowWidth())
	m.winHeightInput = strconv.Itoa(cfg.EffectiveWindowHeight())
	m.syncScrollbackInput()
}

func (m *Controller) syncScrollbackInput() {
	cfg := m.cfg()
	if cfg.Terminal.ScrollbackMB > 0 {
		m.scrollbackMBInput = strconv.Itoa(cfg.Terminal.EffectiveScrollbackMB())
	} else {
		m.scrollbackMBInput = ""
	}
}

func (m *Controller) setTerminalScrollbackMB(mb int) {
	norm := 0
	if mb > 0 {
		norm = mb
		if norm < appcfg.MinTerminalScrollbackMB {
			norm = appcfg.MinTerminalScrollbackMB
		}
		if norm > appcfg.MaxTerminalScrollbackMB {
			norm = appcfg.MaxTerminalScrollbackMB
		}
	}
	m.updateConfig(func(c *appcfg.Config) {
		c.Terminal.ScrollbackMB = norm
	})
	m.syncScrollbackInput()
	m.saveConfigAsync()
}

func (m *Controller) commitTerminalScrollbackInput() {
	raw := strings.TrimSpace(m.scrollbackMBInput)
	if raw == "" {
		m.setTerminalScrollbackMB(0)
		return
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		m.syncScrollbackInput()
		return
	}
	if v <= 0 {
		m.setTerminalScrollbackMB(0)
		return
	}
	m.setTerminalScrollbackMB(v)
}

func (m *Controller) commitWindowSizeInputs(applyNow bool) {
	cfg := m.cfg()
	w, errW := strconv.Atoi(strings.TrimSpace(m.winWidthInput))
	h, errH := strconv.Atoi(strings.TrimSpace(m.winHeightInput))
	if errW != nil || w <= 0 {
		w = cfg.EffectiveWindowWidth()
	}
	if errH != nil || h <= 0 {
		h = cfg.EffectiveWindowHeight()
	}
	w, h = appcfg.ClampWindowSize(w, h)
	m.updateConfig(func(c *appcfg.Config) {
		c.WindowWidth = w
		c.WindowHeight = h
		if !c.RememberWindowBounds {
			c.LastWindowX = 0
			c.LastWindowY = 0
			c.LastWindowWidth = 0
			c.LastWindowHeight = 0
			c.HasLastWindowPos = false
			c.LastWindowMaximized = false
		}
	})
	m.syncWindowSizeInputs()
	m.saveConfigAsync()
	if applyNow {
		m.applyWindowSizeNow()
	}
}

func (m *Controller) applyWindowSizeNow() {
	cfg := m.cfg()
	w, h := cfg.EffectiveWindowWidth(), cfg.EffectiveWindowHeight()
	if m.host == nil || m.host.Window() == nil || m.disableDesktop() {
		m.pushToast(
			i18n.T("t_settings_window_updated_title"),
			i18n.Tf("t_settings_window_updated_desc", i18n.Args{"w": w, "h": h}),
			"info",
		)
		return
	}
	win := m.host.Window()
	if cfg.StartMaximized {
		win.Maximize()
		m.pushToast(
			i18n.T("t_settings_window_maximized_title"),
			i18n.Tf("t_settings_window_maximized_desc", i18n.Args{"w": w, "h": h}),
			"success",
		)
		return
	}
	if win.IsMaximized() {
		win.Unmaximize()
	}
	win.SetSize(w, h)
	m.pushToast(
		i18n.T("t_settings_window_applied_title"),
		i18n.Tf("t_settings_window_applied_desc", i18n.Args{"w": w, "h": h}),
		"success",
	)
}

func (m *Controller) captureCurrentWindowSize() {
	cfg := m.cfg()
	if m.host == nil || m.host.Window() == nil || m.disableDesktop() {
		m.syncWindowSizeInputs()
		m.pushToast(
			i18n.T("t_demo_mode_title"),
			i18n.Tf("t_settings_window_demo_keep_desc", i18n.Args{"w": cfg.EffectiveWindowWidth(), "h": cfg.EffectiveWindowHeight()}),
			"info",
		)
		return
	}
	win := m.host.Window()
	w, h := win.Size()
	w, h = appcfg.ClampWindowSize(w, h)
	maxed := win.IsMaximized()
	m.updateConfig(func(c *appcfg.Config) {
		c.WindowWidth = w
		c.WindowHeight = h
		c.StartMaximized = maxed
	})
	m.syncWindowSizeInputs()
	m.saveConfigAsync()
	m.pushToast(
		i18n.T("t_settings_window_captured_title"),
		i18n.Tf("t_settings_window_captured_desc", i18n.Args{"w": w, "h": h}),
		"success",
	)
}

func (m *Controller) setSettingsLayout(layout string) {
	norm := appcfg.SettingsLayoutPage
	if strings.EqualFold(strings.TrimSpace(layout), appcfg.SettingsLayoutDrawer) {
		norm = appcfg.SettingsLayoutDrawer
	}
	m.updateConfig(func(c *appcfg.Config) {
		c.SettingsLayout = norm
	})
	m.saveConfigAsync()
	if norm == appcfg.SettingsLayoutDrawer {
		m.settingsOpen = true
		m.modalRev.Bump()
		if m.host != nil && m.host.ActiveModule() == host.ModuleSettings {
			target := m.prevModuleBeforeSettings
			if target == "" || target == host.ModuleSettings {
				target = host.ModuleAgents
			}
			m.host.Navigate(target, nil)
		}
	} else {
		m.settingsOpen = false
		m.modalRev.Bump()
		if m.host != nil {
			m.host.Navigate(host.ModuleSettings, m.settingsSection)
		}
	}
}

func (m *Controller) closeSettings() {
	m.settingsOpen = false
	m.modalRev.Bump()
	if m.host != nil && m.host.ActiveModule() == host.ModuleSettings {
		target := m.prevModuleBeforeSettings
		if target == "" || target == host.ModuleSettings {
			target = host.ModuleAgents
		}
		m.host.Navigate(target, nil)
	}
}

func (m *Controller) setLanguage(lang string) {
	m.updateConfig(func(c *appcfg.Config) {
		c.Language = lang
	})
	effective := i18n.ResolveLocale("", lang, nil)
	i18n.SetActive(effective)
	if m.host != nil && m.host.Events() != nil {
		uistore.Publish(m.host.Events(), host.LocaleChangedEvent{Locale: effective, RTL: i18n.IsRTL(effective)})
	}
	m.saveConfigAsync()
	uikit.BumpUI()
}

func (m *Controller) applyUserRole(roleID string, fromModal bool) {
	m.updateConfig(func(c *appcfg.Config) {
		c.UserRole = roleID
		c.OnboardingDone = true
	})
	if m.telemetry != nil {
		m.telemetry.SetUserRole(roleID)
		m.invalidateTelemetrySnapCache()
	}
	m.trackFeature(telemetry.CategorySwitch, "role."+roleID, "heatmap", map[string]string{"role": roleID})
	m.saveConfigAsync()
	if fromModal {
		m.roleOnboardingOpen = false
		m.modalRev.Bump()
	}
	m.heatmapRev.Bump()
	m.settingsRev.Bump()
	m.pushToast(i18n.T("t_heatmap_role_switched_toast"), i18n.T(roleTitleKeyFor(roleID)), "success")
}

func (m *Controller) refreshAutoStartStateAsync() {
	if m.autoStartBusy {
		return
	}
	if m.isDemo() || m.disableDesktop() {
		m.autoStartChecked = true
		return
	}
	m.autoStartBusy = true
	go func() {
		enabled, err := syspower.IsAutoStartEnabled()
		m.updateUI(func() {
			m.autoStartBusy = false
			m.autoStartChecked = true
			if err == nil {
				m.autoStartEnabled = enabled
			}
		})
	}()
}

func (m *Controller) setAppAutoStartOnLogin(enabled bool) {
	if m.isDemo() || m.disableDesktop() {
		m.autoStartEnabled = enabled
		m.autoStartChecked = true
		return
	}
	m.autoStartBusy = true
	go func() {
		exePath, err := os.Executable()
		if err == nil {
			err = syspower.SetAutoStartEnabled(enabled, exePath, nil)
		}
		m.updateUI(func() {
			m.autoStartBusy = false
			m.autoStartChecked = true
			if err != nil {
				m.pushToast(i18n.T("t_shell_autostart_label"), i18n.FormatError(err), "error")
				return
			}
			m.autoStartEnabled = enabled
		})
	}()
}

func (m *Controller) setAwakeMode(mode string) {
	m.updateConfig(func(c *appcfg.Config) {
		c.AwakeMode = mode
	})
	m.saveConfigAsync()
	if m.isDemo() || m.disableDesktop() {
		return
	}
	go func() {
		if mode == appcfg.AwakeModeAlways {
			_ = syspower.SetAwake(false)
		} else if mode == appcfg.AwakeModeOff {
			_ = syspower.ClearAwake()
		}
	}()
}

func (m *Controller) setWindowVibrancy(mode string) {
	norm := (appcfg.TerminalConfig{WindowVibrancy: mode}).NormalizedWindowVibrancy()
	m.updateConfig(func(c *appcfg.Config) {
		c.Terminal.WindowVibrancy = norm
	})
	m.saveConfigAsync()
}

func (m *Controller) setQuakeShortcut(shortcut string) {
	val := strings.TrimSpace(shortcut)
	m.updateConfig(func(c *appcfg.Config) {
		c.Terminal.QuakeShortcut = val
	})
	m.saveConfigAsync()
}

func (m *Controller) refreshExplorerMenuStateAsync() {
	if m.explorerMenuBusy {
		return
	}
	if m.isDemo() || m.disableDesktop() {
		m.explorerMenuChecked = true
		m.explorerMenuRegistered = m.cfg().Terminal.ExplorerContextMenu
		return
	}
	m.explorerMenuBusy = true
	go func() {
		registered := uikit.IsExplorerContextMenuRegistered()
		m.updateUI(func() {
			m.explorerMenuBusy = false
			m.explorerMenuChecked = true
			m.explorerMenuRegistered = registered
		})
	}()
}

func (m *Controller) toggleExplorerContextMenu() {
	if m.explorerMenuBusy {
		return
	}
	wantRegister := !m.explorerMenuRegistered
	label := i18n.T("t_term_cfg_explorer_menu_label")
	if m.isDemo() || m.disableDesktop() {
		m.explorerMenuChecked = true
		m.explorerMenuRegistered = wantRegister
		m.updateConfig(func(c *appcfg.Config) {
			c.Terminal.ExplorerContextMenu = wantRegister
		})
		m.saveConfigAsync()
		if wantRegister {
			m.pushToast(i18n.T("t_term_cfg_explorer_menu"), i18n.T("t_term_cfg_explorer_menu_on"), "success")
		} else {
			m.pushToast(i18n.T("t_term_cfg_explorer_menu"), i18n.T("t_term_cfg_explorer_menu_off"), "info")
		}
		return
	}
	m.explorerMenuBusy = true
	go func() {
		var err error
		if wantRegister {
			var exePath string
			exePath, err = os.Executable()
			if err == nil {
				err = uikit.RegisterExplorerContextMenu(exePath, label)
			}
		} else {
			err = uikit.UnregisterExplorerContextMenu()
		}
		actual := uikit.IsExplorerContextMenuRegistered()
		m.updateUI(func() {
			m.explorerMenuBusy = false
			m.explorerMenuChecked = true
			m.explorerMenuRegistered = actual
			m.updateConfig(func(c *appcfg.Config) {
				c.Terminal.ExplorerContextMenu = actual
			})
			m.saveConfigAsync()
			if err != nil {
				m.pushToast(i18n.T("t_term_cfg_explorer_menu"), i18n.FormatError(err), "error")
				return
			}
			if actual {
				m.pushToast(i18n.T("t_term_cfg_explorer_menu"), i18n.T("t_term_cfg_explorer_menu_on"), "success")
			} else {
				m.pushToast(i18n.T("t_term_cfg_explorer_menu"), i18n.T("t_term_cfg_explorer_menu_off"), "info")
			}
		})
	}()
}

func (m *Controller) reloadGatewayPort() {
	if m.host == nil {
		return
	}
	if gw, ok := host.UseService[host.GatewayRuntimePort](m.host); ok && gw != nil {
		gw.Reload()
	}
}

func (m *Controller) openCustomConfigManager() {
	if m.host == nil {
		return
	}
	if agentPort, ok := host.UseService[registry.AgentRuntimePort](m.host); ok && agentPort != nil {
		agentPort.OpenCustomConfigModal(-1)
		return
	}
	m.host.Navigate(host.ModuleAgents, nil)
}

// =========================================================================
// 系统字体异步枚举
// =========================================================================

func (m *Controller) ensureSystemFontsLoaded(force bool) {
	if m.fontsLoading {
		return
	}
	if m.fontsLoaded && !force {
		return
	}
	if m.isDemo() || m.disableDesktop() {
		m.systemFonts = termkit.NormalizeFontList([]termkit.SystemFont{
			{Family: "Maple Mono NF CN", Monospace: true},
			{Family: "Sarasa Term SC Nerd", Monospace: true},
			{Family: "Cascadia Code", Monospace: true},
			{Family: "Cascadia Mono", Monospace: true},
			{Family: "JetBrains Mono", Monospace: true},
			{Family: "Fira Code", Monospace: true},
			{Family: "Consolas", Monospace: true},
			{Family: "Courier New", Monospace: true},
			{Family: "Microsoft YaHei UI", Monospace: false},
			{Family: "Segoe UI", Monospace: false},
			{Family: "HarmonyOS Sans SC", Monospace: false},
		})
		m.fontsLoaded = true
		return
	}
	m.fontsLoading = true
	go func() {
		fonts := termkit.ListSystemFonts()
		m.updateUI(func() {
			m.systemFonts = fonts
			m.fontsLoaded = true
			m.fontsLoading = false
		})
	}()
}

// =========================================================================
// 五层存储中枢统计、维护、备份校验与还原、重置、更新
// =========================================================================

func (m *Controller) setStorageStats(st storage.HubStats) {
	m.storageStats = st
	if m.about.SnapshotLoaded {
		m.applyAboutSnapshot(st)
	}
}

func (m *Controller) refreshStorageStatsAsync() {
	if m.isDemo() {
		docCount := int64(24)
		if m.host != nil {
			if sp, ok := host.UseService[host.SessionRuntimePort](m.host); ok && sp != nil {
				if n := len(sp.AllSessions()); n > 0 {
					docCount = int64(n)
				}
			}
		}
		m.runtimeUsage = captureRuntimeUsage()
		m.setStorageStats(storage.HubStats{
			DataRoot:       `%APPDATA%\agent_deck`,
			Mode:           appcfg.DataModeInstalled,
			AppVersion:     updater.BuildVersion,
			CoreEngine:     "Turso Rust (MVCC)",
			CoreBytes:      1240 * 1024,
			KVEngine:       "CockroachDB Pebble v2",
			KVBytes:        4680 * 1024,
			AnalyticsName:  "DuckDB 2.0 LTS",
			AnalyticsBytes: 2150 * 1024,
			SearchName:     "Alibaba Zvec (Proxima) + SQLite FTS5 trigram",
			SearchBytes:    3890 * 1024,
			SnapshotsBytes: 620 * 1024,
			BackupsBytes:   2450 * 1024,
			LogsBytes:      340 * 1024,
			OtherBytes:     410 * 1024,
			ZvecActive:     true,
			IndexedDocs:    docCount,
			BackupCount:    len(m.backups),
		})
		return
	}
	if m.host == nil || m.host.Hub() == nil {
		return
	}
	if m.storageStatsLoading {
		m.storageStatsPending = true
		return
	}
	m.storageStatsLoading = true
	hub := m.host.Hub()
	go func() {
		st := hub.Stats()
		rt := captureRuntimeUsage()
		m.updateUI(func() {
			m.storageStatsLoading = false
			m.runtimeUsage = rt
			m.setStorageStats(st)
			if m.storageStatsPending {
				m.storageStatsPending = false
				m.refreshStorageStatsAsync()
			}
		})
	}()
}

func (m *Controller) createManualBackupAsync() {
	if m.isDemo() {
		now := time.Now().UTC()
		m.backups = append([]storage.BackupInfo{{
			ID:         fmt.Sprintf("bk-demo-%s", now.Format("150405")),
			Reason:     "manual",
			AppVersion: updater.BuildVersion,
			CreatedAt:  now,
			TotalBytes: 2450 * 1024,
			DirPath:    fmt.Sprintf("demo://backups/%d", now.UnixNano()),
			Files: []storage.BackupFileDigest{
				{RelPath: "config/app.json", Size: 18432},
				{RelPath: "core/meta.db", Size: 1240 * 1024},
			},
		}}, m.backups...)
		st := m.storageStats
		st.BackupCount = len(m.backups)
		m.setStorageStats(st)
		m.pushToast(i18n.T("t_demo_storage_backup_title"), i18n.T("t_demo_storage_backup_desc"), "success")
		return
	}
	if m.host == nil || m.host.Hub() == nil || m.storageBusy {
		return
	}
	m.storageBusy = true
	hub := m.host.Hub()
	go func() {
		bk, err := hub.CreateBackup("manual")
		st := hub.Stats()
		m.updateUI(func() {
			m.storageBusy = false
			m.setStorageStats(st)
			if err != nil {
				m.pushToast(i18n.T("t_settings_storage_backup_failed"), i18n.FormatError(err), "error")
				return
			}
			m.pushToast(
				i18n.T("t_settings_storage_backup_done_title"),
				i18n.Tf("t_settings_storage_backup_done_desc", i18n.Args{
					"id":    bk.ID,
					"size":  formatByteSize(bk.TotalBytes),
					"files": len(bk.Files),
				}),
				"success",
			)
			m.refreshBackupListAsync()
		})
	}()
}

func (m *Controller) compactStorageAsync() {
	if m.isDemo() {
		m.pushToast(i18n.T("t_demo_storage_compact_title"), i18n.T("t_demo_storage_compact_desc"), "success")
		return
	}
	if m.host == nil || m.host.Hub() == nil || m.storageBusy {
		return
	}
	m.storageBusy = true
	hub := m.host.Hub()
	go func() {
		err := hub.CompactAll()
		st := hub.Stats()
		m.updateUI(func() {
			m.storageBusy = false
			m.setStorageStats(st)
			if err != nil {
				m.pushToast(i18n.T("t_settings_storage_compact_failed"), i18n.FormatError(err), "error")
				return
			}
			m.pushToast(
				i18n.T("t_settings_storage_compact_done_title"),
				i18n.Tf("t_settings_storage_compact_done_desc", i18n.Args{"size": formatByteSize(st.TotalDiskBytes())}),
				"success",
			)
		})
	}()
}

func (m *Controller) requestRebuildSearchIndex() {
	if m.isDemo() {
		m.pushToast(
			i18n.T("t_settings_storage_rebuild_search_done"),
			i18n.Tf("t_settings_storage_rebuild_search_done_desc", i18n.Args{
				"before": formatByteSize(m.storageStats.SearchBytes),
				"after":  formatByteSize(m.storageStats.SearchBytes / 4),
			}),
			"success",
		)
		return
	}
	if m.host == nil || m.host.Hub() == nil || m.storageBusy {
		return
	}
	m.host.Confirm(host.ConfirmSpec{
		Title:        i18n.T("t_settings_storage_rebuild_search_confirm_title"),
		Message:      i18n.T("t_settings_storage_rebuild_search_confirm_msg"),
		ConfirmLabel: i18n.T("t_settings_storage_rebuild_search_confirm_btn"),
		OnConfirm:    func() { m.rebuildSearchIndexAsync() },
	})
}

func (m *Controller) rebuildSearchIndexAsync() {
	if m.host == nil || m.host.Hub() == nil || m.storageBusy {
		return
	}
	m.storageBusy = true
	hub := m.host.Hub()
	go func() {
		beforeBytes, afterBytes, err := hub.RebuildSearchIndex()
		st := hub.Stats()
		m.updateUI(func() {
			m.storageBusy = false
			m.setStorageStats(st)
			if err != nil {
				m.pushToast(i18n.T("t_settings_storage_rebuild_search_failed"), i18n.FormatError(err), "error")
				return
			}
			m.pushToast(
				i18n.T("t_settings_storage_rebuild_search_done"),
				i18n.Tf("t_settings_storage_rebuild_search_done_desc", i18n.Args{
					"before": formatByteSize(beforeBytes),
					"after":  formatByteSize(afterBytes),
				}),
				"success",
			)
			if sp, ok := host.UseService[host.SessionRuntimePort](m.host); ok && sp != nil {
				sp.ReloadSessions()
			}
			if rp, ok := host.UseService[host.RulesRuntimePort](m.host); ok && rp != nil {
				rp.ReloadAssets()
			}
		})
	}()
}

func (m *Controller) archiveAnalyticsAsync() {
	if m.isDemo() {
		m.pushToast(i18n.T("t_demo_storage_archive_title"), i18n.T("t_demo_storage_archive_desc"), "success")
		return
	}
	if m.host == nil || m.host.Hub() == nil || m.host.Hub().Analytics == nil || m.storageBusy {
		return
	}
	m.storageBusy = true
	days := m.cfg().Storage.ArchiveAfterDays
	if days <= 0 {
		days = 30
	}
	hub := m.host.Hub()
	go func() {
		res, err := hub.Analytics.ArchiveColdDataToParquet(days)
		st := hub.Stats()
		m.updateUI(func() {
			m.storageBusy = false
			m.setStorageStats(st)
			if err != nil {
				m.pushToast(i18n.T("t_settings_storage_archive_failed"), i18n.FormatError(err), "error")
				return
			}
			if res.GatewayRowsArchived == 0 && res.SSHRowsArchived == 0 {
				m.pushToast(
					i18n.T("t_settings_storage_archive_none_title"),
					i18n.Tf("t_settings_storage_archive_none_desc", i18n.Args{"days": days}),
					"info",
				)
				return
			}
			m.pushToast(
				i18n.T("t_settings_storage_archive_done_title"),
				i18n.Tf("t_settings_storage_archive_done_desc", i18n.Args{
					"gw":  res.GatewayRowsArchived,
					"ssh": res.SSHRowsArchived,
				}),
				"success",
			)
		})
	}()
}

func (m *Controller) openAppDataFolder() {
	if m.isDemo() {
		m.pushToast(i18n.T("t_demo_mode_title"), i18n.T("t_demo_data_dir_notice"), "info")
		return
	}
	dir := ""
	if m.host != nil {
		dir = m.host.DataDir()
	}
	if dir == "" || dir == "." {
		if d, err := appcfg.DefaultDir(); err == nil {
			dir = d
		}
	}
	if err := registry.OpenInExplorer(dir); err != nil {
		m.pushToast(i18n.T("t_common_open_dir_failed"), i18n.FormatError(err), "error")
	}
}

func (m *Controller) openStorageSubDir(targetDir string) {
	if m.isDemo() {
		m.pushToast(i18n.T("t_demo_mode_title"), i18n.T("t_demo_data_dir_notice"), "info")
		return
	}
	dir := strings.TrimSpace(targetDir)
	if dir != "" {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			dir = ""
		}
	}
	if dir == "" {
		m.openAppDataFolder()
		return
	}
	if err := registry.OpenInExplorer(dir); err != nil {
		m.pushToast(i18n.T("t_common_open_dir_failed"), i18n.FormatError(err), "error")
	}
}

func (m *Controller) resolveResetTargets() (dataDir, configFile string) {
	if m.host != nil {
		dataDir = strings.TrimSpace(m.host.Layout().Root)
		if dataDir == "" {
			dataDir = strings.TrimSpace(m.host.DataDir())
		}
		configFile = strings.TrimSpace(m.host.ConfigPath())
		if configFile == "" {
			configFile = strings.TrimSpace(m.host.Layout().ConfigFile)
		}
	}
	if dataDir != "" {
		if abs, err := filepath.Abs(dataDir); err == nil {
			dataDir = filepath.Clean(abs)
		} else {
			dataDir = filepath.Clean(dataDir)
		}
	}
	if configFile != "" {
		if abs, err := filepath.Abs(configFile); err == nil {
			configFile = filepath.Clean(abs)
		} else {
			configFile = filepath.Clean(configFile)
		}
	}
	return dataDir, configFile
}

func (m *Controller) requestResetAppDataAndRelaunch() {
	if m.isDemo() {
		m.showResetConfirmation(updater.ResetDataPlan{DataDir: "demo://memory"})
		return
	}
	dataDir, configFile := m.resolveResetTargets()
	go func() {
		plan, err := updater.PlanResetData(dataDir, configFile)
		m.updateUI(func() {
			if err != nil {
				m.pushToast(i18n.T("t_settings_storage_reset_failed"), i18n.FormatError(err), "error")
				return
			}
			m.showResetConfirmation(plan)
		})
	}()
}

func (m *Controller) showResetConfirmation(plan updater.ResetDataPlan) {
	modeText := appcfg.DataModeInstalled.Label()
	if m.host != nil && m.host.Layout().Mode.Label() != "" {
		modeText = m.host.Layout().Mode.Label()
	}
	details := i18n.T("t_settings_storage_reset_delete_list") + "\n"
	for _, target := range plan.Targets {
		details += target.Path + "\n"
	}
	if len(plan.Preserved) > 0 {
		details += "\n" + i18n.T("t_settings_storage_reset_preserved_list") + "\n" + strings.Join(plan.Preserved, "\n")
	}
	if m.host != nil {
		m.host.Confirm(host.ConfirmSpec{
			Title:        i18n.T("t_settings_storage_reset_confirm_title"),
			Message:      i18n.Tf("t_settings_storage_reset_confirm_msg", i18n.Args{"mode": modeText, "path": plan.DataDir}),
			Details:      details,
			ConfirmLabel: i18n.T("t_settings_storage_reset_confirm_ok"),
			Danger:       true,
			OnConfirm:    func() { m.executeResetPlanAndRelaunch(plan) },
		})
	}
}

func (m *Controller) executeResetPlanAndRelaunch(plan updater.ResetDataPlan) {
	if m.isDemo() {
		m.updateConfig(func(c *appcfg.Config) {
			*c = appcfg.DefaultConfig()
		})
		m.loadDemoData()
		m.pushToast(i18n.T("t_settings_storage_reset_btn"), i18n.T("t_settings_storage_reset_demo_done"), "success")
		return
	}
	go func() {
		exePath, err := os.Executable()
		script := ""
		if err == nil {
			script, err = updater.PrepareResetDataScriptWithPlan(plan, exePath, os.Args[1:])
		}
		if err == nil {
			err = updater.LaunchApplyScript(script)
		}
		m.updateUI(func() {
			if err != nil {
				m.pushToast(i18n.T("t_settings_storage_reset_failed"), i18n.FormatError(err), "error")
				return
			}
			m.pushToast(i18n.T("t_settings_storage_reset_starting_title"), i18n.T("t_settings_storage_reset_starting_desc"), "success")
			if m.host != nil {
				m.host.RequestQuitForRelaunch()
			}
		})
	}()
}

// =========================================================================
// 历史数据备份列表、SHA256 完整性校验与一键还原
// =========================================================================

func (m *Controller) ensureBackupListLoaded() {
	if m.backupsLoaded || m.backupsLoading {
		return
	}
	m.refreshBackupListAsync()
}

func (m *Controller) refreshBackupListAsync() {
	if m.backupsLoading {
		return
	}
	if m.isDemo() {
		m.backupsLoaded = true
		m.backupErr = ""
		if len(m.backups) == 0 {
			m.seedDemoBackups()
		}
		return
	}
	backupsDir := ""
	if m.host != nil {
		backupsDir = strings.TrimSpace(m.host.Layout().BackupsDir)
		if backupsDir == "" && strings.TrimSpace(m.host.DataDir()) != "" {
			backupsDir = filepath.Join(m.host.DataDir(), "backups")
		}
	}
	if backupsDir == "" {
		m.backupsLoaded = true
		return
	}
	m.backupsLoading = true
	m.backupErr = ""
	go func() {
		list, err := storage.ListBackups(backupsDir)
		m.updateUI(func() {
			m.backupsLoading = false
			m.backupsLoaded = true
			if err != nil {
				m.backupErr = i18n.FormatError(err)
				return
			}
			m.backups = list
			st := m.storageStats
			st.BackupCount = len(list)
			m.setStorageStats(st)
		})
	}()
}

func (m *Controller) verifyBackupAsync(backupDir string) {
	if backupDir == "" || m.backupBusyDir == backupDir {
		return
	}
	if m.isDemo() {
		fileCount := 3
		for _, bk := range m.backups {
			if bk.DirPath == backupDir && len(bk.Files) > 0 {
				fileCount = len(bk.Files)
				break
			}
		}
		m.backupVerify[backupDir] = BackupVerifyState{
			CheckedAt: time.Now(),
			OK:        true,
		}
		m.pushToast(i18n.T("t_settings_backup_verify_ok_title"), i18n.Tf("t_settings_backup_verify_ok_desc", i18n.Args{"count": fileCount}), "success")
		return
	}
	m.backupBusyDir = backupDir
	go func() {
		info, err := storage.VerifyBackup(backupDir)
		m.updateUI(func() {
			m.backupBusyDir = ""
			if err != nil {
				m.backupVerify[backupDir] = BackupVerifyState{
					CheckedAt: time.Now(),
					OK:        false,
					ErrMsg:    i18n.FormatError(err),
				}
				m.pushToast(i18n.T("t_settings_backup_verify_fail_title"), i18n.FormatError(err), "error")
				return
			}
			m.backupVerify[backupDir] = BackupVerifyState{
				CheckedAt: time.Now(),
				OK:        true,
			}
			m.pushToast(
				i18n.T("t_settings_backup_verify_ok_title"),
				i18n.Tf("t_settings_backup_verify_ok_desc", i18n.Args{"count": len(info.Files)}),
				"success",
			)
		})
	}()
}

func (m *Controller) requestRestoreBackup(bk storage.BackupInfo) {
	if m.backupRestoring {
		return
	}
	if m.host != nil {
		m.host.Confirm(host.ConfirmSpec{
			Title: i18n.T("t_settings_backup_restore_confirm_title"),
			Message: i18n.Tf("t_settings_backup_restore_confirm_msg", i18n.Args{
				"id":    bk.ID,
				"time":  m.formatDateTimeWithTZ(bk.CreatedAt),
				"files": len(bk.Files),
			}),
			Details: i18n.Tf("t_settings_backup_row_meta", i18n.Args{
				"size":  formatByteSize(bk.TotalBytes),
				"files": len(bk.Files),
				"id":    bk.ID,
			}),
			ConfirmLabel: i18n.T("t_settings_backup_restore_confirm_btn"),
			Danger:       true,
			OnConfirm:    func() { m.restoreBackupAsync(bk) },
		})
	}
}

func (m *Controller) restoreBackupAsync(bk storage.BackupInfo) {
	if m.isDemo() {
		m.pushToast(
			i18n.T("t_settings_backup_restore_ok_title"),
			i18n.T("t_settings_backup_restore_demo"),
			"success",
		)
		return
	}
	if m.backupRestoring || m.host == nil {
		return
	}
	restorePort, ok := host.UseService[host.StorageRestorePort](m.host)
	if !ok || restorePort == nil {
		m.pushToast(
			i18n.T("t_settings_backup_restore_fail_title"),
			"storage restore service is not registered",
			"error",
		)
		return
	}
	m.backupRestoring = true
	m.backupBusyDir = bk.DirPath

	go func() {
		err := restorePort.RestoreBackup(bk.DirPath, bk.ID)
		m.updateUI(func() {
			m.backupRestoring = false
			m.backupBusyDir = ""
			if err != nil {
				m.pushToast(i18n.T("t_settings_backup_restore_fail_title"), i18n.FormatError(err), "error")
				return
			}
			m.refreshBackupListAsync()
			m.refreshStorageStatsAsync()
			m.pushToast(
				i18n.T("t_settings_backup_restore_ok_title"),
				i18n.Tf("t_settings_backup_row_meta", i18n.Args{
					"size":  formatByteSize(bk.TotalBytes),
					"files": len(bk.Files),
					"id":    bk.ID,
				}),
				"success",
			)
		})
	}()
}

// =========================================================================
// 应用内版本更新检查与下载应用
// =========================================================================

func (m *Controller) checkForUpdatesAsync(silent bool) {
	if m.isDemo() {
		m.updateResult = &updater.CheckResult{
			CurrentVersion: updater.BuildVersion,
			LatestVersion:  updater.BuildVersion,
			HasUpdate:      false,
			CheckedAt:      time.Now().UTC(),
		}
		if !silent {
			m.pushToast(
				i18n.T("t_demo_updater_latest_title"),
				i18n.Tf("t_settings_updater_current_version_desc", i18n.Args{"version": updater.DisplayVersion()}),
				"info",
			)
		}
		return
	}
	if m.updateChecking {
		return
	}
	cfg := m.cfg().Updater
	if strings.TrimSpace(cfg.FeedURL) == "" && strings.TrimSpace(cfg.GitHubRepo) == "" {
		if !silent {
			m.updateErr = i18n.T("t_settings_updater_no_source_err")
			m.pushToast(i18n.T("t_settings_updater_no_source_title"), m.updateErr, "warning")
		}
		return
	}
	m.updateChecking = true
	m.updateErr = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		res, err := updater.CheckUpdate(ctx, cfg)
		m.updateUI(func() {
			m.updateChecking = false
			if err != nil {
				m.updateErr = i18n.FormatError(err)
				if !silent {
					m.pushToast(i18n.T("t_settings_updater_check_failed"), m.updateErr, "error")
				}
				return
			}
			m.updateErr = ""
			cp := res
			m.updateResult = &cp
			if res.HasUpdate {
				m.pushToast(
					i18n.Tf("t_settings_updater_found_title", i18n.Args{"version": strings.TrimPrefix(res.LatestVersion, "v")}),
					i18n.T("t_settings_updater_found_desc"),
					"success",
				)
			} else if !silent {
				m.pushToast(
					i18n.T("t_settings_updater_latest_title"),
					i18n.Tf("t_settings_updater_current_version_desc", i18n.Args{"version": updater.DisplayVersion()}),
					"info",
				)
			}
		})
	}()
}

func (m *Controller) downloadAndApplyUpdateAsync() {
	if m.isDemo() {
		m.pushToast(i18n.T("t_demo_mode_title"), i18n.T("t_demo_updater_apply_desc"), "info")
		return
	}
	if m.updateApplying || m.updateResult == nil || m.updateResult.Release == nil || m.host == nil {
		return
	}
	rel := *m.updateResult.Release
	layout := m.host.Layout()
	mode := layout.Mode
	if mode == "" {
		mode = appcfg.DataModeInstalled
	}
	assetURL, shaHex, kind, err := updater.SelectAssetForMode(rel, mode)
	if err != nil {
		m.pushToast(i18n.T("t_settings_updater_cannot_upgrade"), i18n.FormatError(err), "error")
		return
	}
	exePath, err := os.Executable()
	if err != nil {
		m.pushToast(i18n.T("t_settings_updater_locate_exe_failed"), i18n.FormatError(err), "error")
		return
	}

	m.updateApplying = true
	m.updateProgress = 0
	m.updateErr = ""
	hub := m.host.Hub()
	backupBefore := m.cfg().Updater.BackupBeforeUpgrade
	stageBase := strings.TrimSpace(layout.TempDir)
	if stageBase == "" {
		stageBase = layout.LogsDir
	}
	stageRoot := filepath.Join(stageBase, "update_stage_"+strings.TrimPrefix(rel.Version, "v"))

	go func() {
		if backupBefore && hub != nil {
			reason := fmt.Sprintf("pre_update_to_v%s", strings.TrimPrefix(rel.Version, "v"))
			if _, berr := hub.CreateBackup(reason); berr != nil {
				m.updateUI(func() {
					m.updateApplying = false
					m.updateErr = i18n.Tf("t_settings_updater_pre_backup_failed", i18n.Args{"err": i18n.FormatError(berr)})
					m.pushToast(i18n.T("t_settings_updater_aborted_title"), m.updateErr, "error")
				})
				return
			}
		}

		ext := ".zip"
		if kind == "installer" {
			ext = ".exe"
		}
		downloadPath := filepath.Join(stageRoot, "agent_deck_update"+ext)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		_, derr := updater.DownloadAndVerify(ctx, assetURL, shaHex, downloadPath, func(got, total int64) {
			if total > 0 {
				pct := float32(got) / float32(total)
				m.updateUI(func() {
					m.updateProgress = pct
				})
			}
		})
		if derr != nil {
			m.updateUI(func() {
				m.updateApplying = false
				m.updateErr = i18n.FormatError(derr)
				m.pushToast(i18n.T("t_settings_updater_download_failed"), m.updateErr, "error")
			})
			return
		}

		scriptPath, serr := updater.PrepareApplyScript(kind, downloadPath, exePath, stageRoot)
		if serr != nil {
			m.updateUI(func() {
				m.updateApplying = false
				m.updateErr = i18n.FormatError(serr)
				m.pushToast(i18n.T("t_settings_updater_script_failed"), m.updateErr, "error")
			})
			return
		}
		if lerr := updater.LaunchApplyScript(scriptPath); lerr != nil {
			m.updateUI(func() {
				m.updateApplying = false
				m.updateErr = i18n.FormatError(lerr)
				m.pushToast(i18n.T("t_settings_updater_launch_failed"), m.updateErr, "error")
			})
			return
		}
		m.updateUI(func() {
			m.pushToast(i18n.T("t_settings_updater_restarting_title"), i18n.T("t_settings_updater_restarting_desc"), "success")
			if m.host != nil {
				m.host.RequestQuitForRelaunch()
			}
		})
	}()
}

// =========================================================================
// 变更审计历史与异步快照核验（不阻塞渲染循环）
// =========================================================================

func (m *Controller) prependChangeRecord(rec appcfg.ChangeRecord) {
	if rec.Timestamp.IsZero() {
		rec.Timestamp = time.Now().UTC()
	}
	if rec.ID == "" {
		rec.ID = fmt.Sprintf("chg-%d", time.Now().UnixNano())
	}
	if rec.ActionCode == "" {
		rec.ActionCode = appcfg.NormalizeActionCode(rec.Action, rec.Category)
	}
	// 去重避免重复追加同一 ID
	filtered := make([]appcfg.ChangeRecord, 0, len(m.changeLogs)+1)
	filtered = append(filtered, rec)
	for _, existing := range m.changeLogs {
		if existing.ID != rec.ID {
			filtered = append(filtered, existing)
		}
	}
	m.changeLogs = filtered
	if m.selectedChangeID == "" {
		m.selectedChangeID = rec.ID
	}
	delete(m.historySnapCache, rec.ID)
	m.resetHistoryDiffCache()
}

const changeLogReloadCoalesceDelay = 80 * time.Millisecond

func (m *Controller) scheduleChangeLogsReload() {
	if m.isDemo() || m.host == nil {
		return
	}
	m.changeLogReloadMu.Lock()
	if m.changeLogReloadClosed {
		m.changeLogReloadMu.Unlock()
		return
	}
	if m.changeLogReloadRunning {
		m.changeLogReloadDirty = true
		m.changeLogReloadMu.Unlock()
		return
	}
	if m.changeLogReloadTimer != nil {
		m.changeLogReloadMu.Unlock()
		return
	}
	m.changeLogReloadTimer = time.AfterFunc(changeLogReloadCoalesceDelay, func() {
		m.changeLogReloadMu.Lock()
		m.changeLogReloadTimer = nil
		if m.changeLogReloadClosed {
			m.changeLogReloadMu.Unlock()
			return
		}
		m.changeLogReloadMu.Unlock()
		m.runCoalescedChangeLogsReload()
	})
	m.changeLogReloadMu.Unlock()
}

func (m *Controller) runCoalescedChangeLogsReload() {
	if m.isDemo() || m.host == nil {
		return
	}
	m.changeLogReloadMu.Lock()
	if m.changeLogReloadClosed {
		m.changeLogReloadMu.Unlock()
		return
	}
	if m.changeLogReloadRunning {
		m.changeLogReloadDirty = true
		m.changeLogReloadMu.Unlock()
		return
	}
	m.changeLogReloadRunning = true
	m.changeLogReloadDirty = false
	m.changeLogReloadMu.Unlock()

	dataDir := m.host.DataDir()
	go func() {
		for {
			logs, err := appcfg.ListChangeLogs(dataDir, 300)
			m.changeLogReloadMu.Lock()
			closed := m.changeLogReloadClosed
			dirty := m.changeLogReloadDirty
			if closed || !dirty {
				m.changeLogReloadRunning = false
				m.changeLogReloadDirty = false
				m.changeLogReloadMu.Unlock()
				if !closed && err == nil {
					m.updateUI(func() {
						m.changeLogs = logs
						m.historySnapCache = map[string]HistorySnapStatus{}
					})
				}
				return
			}
			m.changeLogReloadDirty = false
			m.changeLogReloadMu.Unlock()
		}
	}()
}

func (m *Controller) stopChangeLogsReload() {
	m.changeLogReloadMu.Lock()
	m.changeLogReloadClosed = true
	if m.changeLogReloadTimer != nil {
		m.changeLogReloadTimer.Stop()
		m.changeLogReloadTimer = nil
	}
	m.changeLogReloadMu.Unlock()
}

func (m *Controller) reloadChangeLogsAsync(silent bool) {
	if m.isDemo() {
		if !silent {
			m.pushToast(i18n.T("t_demo_mode_title"), i18n.Tf("t_demo_changelog_count", i18n.Args{"count": len(m.changeLogs)}), "info")
		}
		return
	}
	if m.host == nil {
		return
	}
	dataDir := m.host.DataDir()
	go func() {
		logs, err := appcfg.ListChangeLogs(dataDir, 300)
		m.updateUI(func() {
			if err != nil {
				if !silent {
					m.pushToast(i18n.T("t_common_changelog_refresh_failed"), i18n.FormatError(err), "error")
				}
				return
			}
			m.changeLogs = logs
			m.historySnapCache = map[string]HistorySnapStatus{}
			m.resetHistoryDiffCache()
			if !silent {
				m.pushToast(i18n.T("t_common_changelog_refreshed_title"), i18n.Tf("t_common_changelog_refreshed_desc", i18n.Args{"count": len(logs)}), "info")
			}
		})
	}()
}

func (m *Controller) ensureHistorySnapChecked(rec appcfg.ChangeRecord) (HistorySnapStatus, bool) {
	if rec.ID == "" {
		return HistorySnapStatus{}, false
	}
	if st, ok := m.historySnapCache[rec.ID]; ok && st.Ready {
		return st, true
	}
	if m.historySnapCheckBusy[rec.ID] {
		return HistorySnapStatus{}, false
	}
	if m.isDemo() {
		st := HistorySnapStatus{
			Ready:      true,
			Exists:     rec.CanRollback && rec.SnapshotPath != "",
			CheckedAt:  time.Now(),
			SizeBytes:  1024,
			HasBase:    rec.AgentID != "" && rec.TargetPath != "",
			BasePath:   rec.SnapshotPath,
			BaseTime:   rec.Timestamp.Add(-2 * time.Hour),
			FileExists: rec.TargetPath != "",
		}
		m.historySnapCache[rec.ID] = st
		return st, true
	}
	m.historySnapCheckBusy[rec.ID] = true
	snapDir := ""
	if m.host != nil {
		snapDir = m.host.SnapDir()
	}
	recCopy := rec
	go func() {
		st := HistorySnapStatus{
			Ready:     true,
			CheckedAt: time.Now(),
		}
		if recCopy.SnapshotPath != "" {
			if fi, err := os.Stat(recCopy.SnapshotPath); err == nil && !fi.IsDir() {
				st.Exists = true
				st.SizeBytes = fi.Size()
			}
		} else if len(recCopy.Files) > 0 {
			allOK := true
			var total int64
			for _, rf := range recCopy.Files {
				if rf.SnapshotPath == "" {
					allOK = false
					continue
				}
				if fi, err := os.Stat(rf.SnapshotPath); err == nil && !fi.IsDir() {
					total += fi.Size()
				} else {
					allOK = false
				}
			}
			st.Exists = allOK
			st.SizeBytes = total
		}
		if recCopy.TargetPath != "" {
			if _, err := os.Stat(recCopy.TargetPath); err == nil {
				st.FileExists = true
			}
		}
		if snapDir != "" && recCopy.AgentID != "" && recCopy.TargetPath != "" {
			if base, ok := appcfg.GetBaselineSnapshot(snapDir, recCopy.AgentID, recCopy.TargetPath); ok {
				st.HasBase = true
				st.BasePath = base.SnapPath
				st.BaseTime = base.CreatedAt
			}
		}
		m.updateUI(func() {
			delete(m.historySnapCheckBusy, recCopy.ID)
			m.historySnapCache[recCopy.ID] = st
		})
	}()
	return HistorySnapStatus{}, false
}

// resolveEnvironmentForReload 根据历史记录的 EnvID/目标路径从宿主完整环境列表还原真实环境（含 WSL Distro 与 HomeDir），
// 防止回滚或基线恢复构建不完整的 WSL 环境而错误回退到 Windows 用户目录或默认 WSL 发行版。
func (m *Controller) resolveEnvironmentForReload(envID, envLabel, targetPath string) (envscan.Environment, bool) {
	id := strings.TrimSpace(envID)
	if m.host != nil {
		for _, env := range m.host.Environments() {
			if id != "" && strings.EqualFold(strings.TrimSpace(env.ID), id) {
				return env, true
			}
		}
	}
	lowID := strings.ToLower(id)
	if strings.HasPrefix(lowID, "wsl") {
		env := envscan.Environment{ID: id, Label: envLabel, Kind: envscan.KindWSL}
		// 解析常见 EnvID 形如 "wsl:Ubuntu-24.04" / "wsl:Ubuntu-24.04:user"
		if parts := strings.Split(id, ":"); len(parts) >= 2 && strings.TrimSpace(parts[1]) != "" {
			env.Distro = strings.TrimSpace(parts[1])
		}
		// 若 TargetPath 为 \\wsl.localhost\<distro>\home\<user>\... 或 \\wsl$\<distro>\home\<user>\...，补全 Distro 与 HomeDir
		norm := strings.ReplaceAll(strings.TrimSpace(targetPath), "/", `\`)
		lowNorm := strings.ToLower(norm)
		for _, pref := range []string{`\\wsl.localhost\`, `\\wsl$\`} {
			if strings.HasPrefix(lowNorm, pref) {
				rest := norm[len(pref):]
				segs := strings.Split(rest, `\`)
				if len(segs) >= 1 && segs[0] != "" && env.Distro == "" {
					env.Distro = segs[0]
				}
				if len(segs) >= 3 && strings.EqualFold(segs[1], "home") && segs[2] != "" {
					env.HomeDir = pref + segs[0] + `\home\` + segs[2]
				} else if len(segs) >= 2 && strings.EqualFold(segs[1], "root") {
					env.HomeDir = pref + segs[0] + `\root`
				}
				break
			}
		}
		if env.Distro == "" || env.HomeDir == "" {
			return env, false
		}
		return env, true
	}
	if strings.HasPrefix(lowID, "ssh") {
		return envscan.Environment{ID: id, Label: envLabel, Kind: envscan.KindSSH}, false
	}
	if m.host != nil {
		for _, env := range m.host.Environments() {
			if env.Kind == envscan.KindWindows {
				return env, true
			}
		}
	}
	return envscan.Environment{ID: id, Label: envLabel, Kind: envscan.KindWindows}, true
}

func changeRecordReloadPaths(rec appcfg.ChangeRecord) []string {
	seen := make(map[string]bool)
	var paths []string
	add := func(path string) {
		if strings.TrimSpace(path) != "" && !seen[path] {
			seen[path] = true
			paths = append(paths, path)
		}
	}
	add(rec.TargetPath)
	for _, file := range rec.Files {
		add(file.TargetPath)
	}
	return paths
}

func rollbackClientReloadRequest(rec appcfg.ChangeRecord, env envscan.Environment, before map[string]string) registry.ClientReloadRequest {
	reloadPaths := changeRecordReloadPaths(rec)
	changeKind := registry.InferChangeKindForProfileSwitch(rec.AgentID, reloadPaths, nil, nil)
	switch strings.ToLower(strings.TrimSpace(rec.Category)) {
	case "account", "oauth":
		changeKind = registry.ChangeKindAccount
	case "mcp":
		if changeKind != registry.ChangeKindAccount {
			changeKind = registry.ChangeKindMCP
		}
	}
	removedEnv := false
	if strings.EqualFold(rec.AgentID, "claude") {
		for _, path := range reloadPaths {
			afterRaw, _ := os.ReadFile(path)
			removedEnv = removedEnv || registry.DetectClaudeRemovedEnv(before[path], string(afterRaw))
		}
	}
	return registry.ClientReloadRequest{
		AgentID:          rec.AgentID,
		AgentName:        rec.AgentName,
		Env:              env,
		ChangeKind:       changeKind,
		ChangedAt:        time.Now(),
		WrittenPaths:     reloadPaths,
		ConfigRemovedEnv: removedEnv,
	}
}

func (m *Controller) rollbackChangeRecordAsync(rec appcfg.ChangeRecord) {
	baseFile := filepath.Base(rec.TargetPath)
	if m.isDemo() {
		m.prependChangeRecord(appcfg.ChangeRecord{
			Category:     "rollback",
			Action:       i18n.T("t_common_changelog_rollback_action"),
			ActionCode:   "rollback",
			AgentID:      rec.AgentID,
			AgentName:    rec.AgentName,
			EnvID:        rec.EnvID,
			EnvLabel:     rec.EnvLabel,
			TargetPath:   rec.TargetPath,
			SnapshotPath: rec.SnapshotPath,
			Summary:      i18n.Tf("t_common_changelog_rollback_summary", i18n.Args{"action": rec.Action, "file": baseFile}),
			AddedLines:   rec.RemovedLines,
			RemovedLines: rec.AddedLines,
			DiffPreview:  rec.DiffPreview,
			CanRollback:  true,
		})
		m.pushToast(i18n.T("t_demo_rollback_title"), i18n.Tf("t_demo_rollback_desc", i18n.Args{"file": baseFile}), "success")
		return
	}
	if m.host == nil {
		return
	}
	snapDir := m.host.SnapDir()
	dataDir := m.host.DataDir()
	maxSnaps := m.cfg().EffectiveMaxSnapshots()
	disableDesktop := m.host.DisableDesktop()
	resolvedEnv, envComplete := m.resolveEnvironmentForReload(rec.EnvID, rec.EnvLabel, rec.TargetPath)
	reloadPaths := changeRecordReloadPaths(rec)
	evalReload := func(before map[string]string) *registry.ClientReloadPlan {
		if disableDesktop || !envComplete || strings.TrimSpace(rec.AgentID) == "" {
			return nil
		}
		pl := registry.EvaluateClientReload(rollbackClientReloadRequest(rec, resolvedEnv, before))
		return &pl
	}
	go func() {
		beforeRaw := make(map[string]string)
		if strings.EqualFold(rec.AgentID, "claude") {
			for _, path := range reloadPaths {
				raw, _ := os.ReadFile(path)
				beforeRaw[path] = string(raw)
			}
		}
		rbRec, err := appcfg.RollbackChange(snapDir, dataDir, rec, maxSnaps)
		var reloadPlan *registry.ClientReloadPlan
		if err == nil {
			reloadPlan = evalReload(beforeRaw)
		}
		m.updateUI(func() {
			if err != nil {
				m.host.OpenFileLock(host.FileLockSpec{
					Path:      rec.TargetPath,
					Operation: i18n.T("t_common_op_rollback_config"),
					RetryAction: func() error {
						if _, rerr := appcfg.RollbackChange(snapDir, dataDir, rec, maxSnaps); rerr != nil {
							return rerr
						}
						if rpl := evalReload(beforeRaw); rpl != nil {
							m.updateUI(func() {
								m.host.RefreshAll()
								if reloadPort, ok := host.UseService[registry.ClientReloadPort](m.host); ok && reloadPort != nil {
									reloadPort.PromptClientReload(*rpl)
								}
							})
						}
						return nil
					},
				})
				return
			}
			m.prependChangeRecord(rbRec)
			m.pushToast(i18n.T("t_common_rollback_title"), i18n.Tf("t_common_rollback_desc", i18n.Args{"file": baseFile}), "success")
			m.host.RefreshAll()
			if reloadPlan != nil {
				if reloadPort, ok := host.UseService[registry.ClientReloadPort](m.host); ok && reloadPort != nil {
					reloadPort.PromptClientReload(*reloadPlan)
				}
			}
		})
	}()
}

func (m *Controller) restoreBaselineAsync(agentID, agentName, envID, envLabel, targetPath string) {
	baseFile := filepath.Base(targetPath)
	if m.isDemo() {
		m.prependChangeRecord(appcfg.ChangeRecord{
			Category:    "rollback",
			Action:      i18n.T("t_common_changelog_restore_baseline_action"),
			ActionCode:  "restore_baseline",
			AgentID:     agentID,
			AgentName:   agentName,
			EnvID:       envID,
			EnvLabel:    envLabel,
			TargetPath:  targetPath,
			Summary:     i18n.Tf("t_demo_baseline_summary", i18n.Args{"file": baseFile}),
			CanRollback: true,
		})
		m.pushToast(i18n.T("t_demo_baseline_title"), i18n.Tf("t_demo_baseline_desc", i18n.Args{"file": baseFile}), "success")
		return
	}
	if m.host == nil {
		return
	}
	snapDir := m.host.SnapDir()
	dataDir := m.host.DataDir()
	maxSnaps := m.cfg().EffectiveMaxSnapshots()
	disableDesktop := m.host.DisableDesktop()
	resolvedEnv, envComplete := m.resolveEnvironmentForReload(envID, envLabel, targetPath)
	evalReload := func(before []byte) *registry.ClientReloadPlan {
		if disableDesktop || !envComplete || strings.TrimSpace(agentID) == "" {
			return nil
		}
		removedEnv := false
		if strings.EqualFold(agentID, "claude") && targetPath != "" {
			afterRaw, _ := os.ReadFile(targetPath)
			removedEnv = registry.DetectClaudeRemovedEnv(string(before), string(afterRaw))
		}
		pl := registry.EvaluateClientReload(registry.ClientReloadRequest{
			AgentID:          agentID,
			AgentName:        agentName,
			Env:              resolvedEnv,
			ChangeKind:       registry.ChangeKindConfig,
			ChangedAt:        time.Now(),
			WrittenPaths:     []string{targetPath},
			ConfigRemovedEnv: removedEnv,
		})
		return &pl
	}
	go func() {
		var beforeRaw []byte
		if strings.EqualFold(agentID, "claude") && targetPath != "" {
			beforeRaw, _ = os.ReadFile(targetPath)
		}
		rbRec, err := appcfg.RestoreBaseline(snapDir, dataDir, agentID, agentName, envID, envLabel, targetPath, maxSnaps)
		var reloadPlan *registry.ClientReloadPlan
		if err == nil {
			reloadPlan = evalReload(beforeRaw)
		}
		m.updateUI(func() {
			if err != nil {
				m.host.OpenFileLock(host.FileLockSpec{
					Path:      targetPath,
					Operation: i18n.T("t_common_op_restore_baseline"),
					RetryAction: func() error {
						if _, rerr := appcfg.RestoreBaseline(snapDir, dataDir, agentID, agentName, envID, envLabel, targetPath, maxSnaps); rerr != nil {
							return rerr
						}
						if rpl := evalReload(beforeRaw); rpl != nil {
							m.updateUI(func() {
								m.host.RefreshAll()
								if reloadPort, ok := host.UseService[registry.ClientReloadPort](m.host); ok && reloadPort != nil {
									reloadPort.PromptClientReload(*rpl)
								}
							})
						}
						return nil
					},
				})
				return
			}
			m.prependChangeRecord(rbRec)
			m.pushToast(i18n.T("t_common_baseline_title"), i18n.Tf("t_common_baseline_desc", i18n.Args{"file": baseFile}), "success")
			m.host.RefreshAll()
			if reloadPlan != nil {
				if reloadPort, ok := host.UseService[registry.ClientReloadPort](m.host); ok && reloadPort != nil {
					reloadPort.PromptClientReload(*reloadPlan)
				}
			}
		})
	}()
}

// =========================================================================
// 功能使用热力图与脱敏统计（telemetry.Collector）
// =========================================================================

func (m *Controller) initTelemetry() {
	if m.telemetry != nil {
		return
	}
	if col, ok := host.UseService[*telemetry.Collector](m.host); ok && col != nil {
		m.telemetry = col
		m.ownsTelemetry = false
		return
	}
	cfg := m.cfg()
	dir := ""
	if m.host != nil && !m.host.IsDemo() {
		dir = m.host.DataDir()
	}
	m.telemetry = telemetry.NewCollector(dir, updater.BuildVersion, cfg.NormalizedUserRole(), cfg.Telemetry.Enabled)
	m.ownsTelemetry = true
	if m.isDemo() {
		role := cfg.NormalizedUserRole()
		if role == "" {
			role = "ai_coder"
		}
		m.telemetry.SeedDemoStats(role)
	}
	m.invalidateTelemetrySnapCache()
}

const telemetrySnapshotCacheTTL = time.Second

func (m *Controller) invalidateTelemetrySnapCache() {
	m.heatmapSnapValid = false
}

// cachedTelemetrySnapshot reuses the last telemetry.Snapshot while TotalEvents() is unchanged
// within the 1s dwell-update window, avoiding per-frame lock acquisition and full map/slice copies.
func (m *Controller) cachedTelemetrySnapshot() telemetry.Snapshot {
	if m.telemetry == nil {
		return telemetry.Snapshot{}
	}
	total := m.telemetry.TotalEvents()
	now := time.Now()
	if m.heatmapSnapValid && m.heatmapSnapCol == m.telemetry && m.heatmapSnapTotal == total && now.Sub(m.heatmapSnapAt) < telemetrySnapshotCacheTTL {
		return m.heatmapSnapCache
	}
	snap := m.telemetry.Snapshot()
	m.heatmapSnapCache = snap
	m.heatmapSnapCol = m.telemetry
	m.heatmapSnapTotal = snap.TotalEvents
	m.heatmapSnapAt = now
	m.heatmapSnapValid = true
	return snap
}

func (m *Controller) uploadTelemetryAsync(manual bool) {
	if m.telemetry == nil || m.telemetryUploading {
		return
	}
	cfg := m.cfg()
	endpoint := strings.TrimSpace(cfg.Telemetry.UploadEndpoint)
	if endpoint == "" {
		if manual {
			m.pushToast(i18n.T("t_heatmap_toast_upload_skip"), i18n.T("t_heatmap_endpoint_placeholder"), "warning")
		}
		return
	}
	if m.isDemo() {
		m.telemetryLastUploadErr = ""
		m.telemetryLastUploadMsg = i18n.T("t_heatmap_toast_upload_ok")
		if manual {
			m.pushToast(i18n.T("t_heatmap_toast_upload_ok"), m.telemetryLastUploadMsg, "success")
		}
		return
	}
	m.telemetryUploading = true
	m.telemetryLastUploadErr = ""
	upCfg := telemetry.UploadConfig{
		Endpoint:  endpoint,
		AuthToken: strings.TrimSpace(cfg.Telemetry.UploadToken),
		BatchSize: cfg.Telemetry.BatchSize,
	}
	col := m.telemetry
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		res, err := col.UploadPendingBatch(ctx, upCfg, nil)
		m.updateUI(func() {
			m.telemetryUploading = false
			m.invalidateTelemetrySnapCache()
			if err != nil {
				m.telemetryLastUploadErr = i18n.FormatError(err)
				if manual {
					m.pushToast(i18n.T("t_heatmap_toast_upload_fail"), m.telemetryLastUploadErr, "error")
				}
				return
			}
			m.telemetryLastUploadErr = ""
			if res.Skipped {
				m.telemetryLastUploadMsg = i18n.T("t_heatmap_toast_upload_skip")
			} else {
				m.telemetryLastUploadMsg = i18n.Tf("t_heatmap_toast_upload_ok_desc", i18n.Args{
					"count":     res.Uploaded,
					"remaining": res.Remaining,
				})
			}
			if manual {
				m.pushToast(i18n.T("t_heatmap_toast_upload_ok"), m.telemetryLastUploadMsg, "success")
			}
		})
	}()
}

func (m *Controller) exportTelemetryJSONAsync() {
	if m.telemetry == nil {
		return
	}
	raw, err := m.telemetry.ExportJSON()
	if err != nil {
		m.pushToast(i18n.T("t_heatmap_toast_export_fail"), i18n.FormatError(err), "error")
		return
	}
	if m.isDemo() {
		m.copyToClipboard(i18n.T("t_heatmap_btn_export"), string(raw))
		return
	}
	outDir := "."
	if m.host != nil && m.host.DataDir() != "" {
		outDir = m.host.DataDir()
	}
	outPath := filepath.Join(outDir, fmt.Sprintf("agent_deck_heatmap_%s.json", time.Now().Format("20060102_150405")))
	go func() {
		werr := os.WriteFile(outPath, raw, 0o600)
		m.updateUI(func() {
			if werr != nil {
				m.pushToast(i18n.T("t_heatmap_toast_export_fail"), i18n.FormatError(werr), "error")
				return
			}
			m.pushToast(i18n.T("t_heatmap_toast_export_ok"), outPath, "success")
		})
	}()
}

// =========================================================================
// 关于页：构建信息、运行时与异步 Exe SHA256
// =========================================================================

func (m *Controller) ensureAboutSnapshotLoaded() {
	if !m.about.SnapshotLoaded {
		m.refreshAboutSnapshot()
	}
}

func (m *Controller) refreshAboutSnapshot() {
	if m.isDemo() {
		m.about.SnapshotLoaded = true
		m.refreshStorageStatsAsync()
		return
	}
	m.applyAboutSnapshot(m.storageStats)
	if m.host != nil && m.host.Hub() != nil {
		m.refreshStorageStatsAsync()
	}
}

func (m *Controller) applyAboutSnapshot(st storage.HubStats) {
	cfg := m.cfg()
	layout := appcfg.DataLayout{}
	dataDir := ""
	cfgPath := ""
	startedAt := time.Now()
	if m.host != nil {
		layout = m.host.Layout()
		dataDir = m.host.DataDir()
		cfgPath = m.host.ConfigPath()
		startedAt = m.host.StartedAt()
	}
	if dataDir == "" {
		dataDir = layout.Root
	}
	if cfgPath == "" {
		cfgPath = layout.ConfigFile
	}
	dataMode := st.Mode
	if dataMode == "" {
		dataMode = layout.Mode
	}
	if dataMode == "" {
		dataMode = appcfg.DataModeInstalled
	}

	envCount := 0
	if m.host != nil {
		envCount = len(m.host.Environments())
	}
	installedAgents := 0
	if m.host != nil {
		if ap, ok := host.UseService[registry.AgentRuntimePort](m.host); ok && ap != nil {
			for _, ag := range ap.Agents() {
				if ag.Installed {
					installedAgents++
				}
			}
		}
	}
	sessionCount := 0
	if m.host != nil {
		if sp, ok := host.UseService[host.SessionRuntimePort](m.host); ok && sp != nil {
			sessionCount = len(sp.AllSessions())
		}
	}

	prevHash := m.about.Snapshot.Runtime.ExeSHA256
	snap := buildinfo.Collect(buildinfo.CollectOptions{
		DemoMode:     m.isDemo(),
		DevMode:      m.host != nil && m.host.IsDev(),
		DataMode:     dataMode,
		DataRoot:     dataDir,
		ConfigPath:   cfgPath,
		LogsDir:      layout.LogsDir,
		StartedAt:    startedAt,
		Locale:       m.effectiveLocale(),
		TimeZone:     cfg.NormalizedTimeZone(),
		ThemePreset:  cfg.NormalizedThemePreset(),
		Appearance:   string(cfg.Appearance()),
		UIScale:      cfg.EffectiveUIScale(),
		AgentCount:   installedAgents,
		EnvCount:     envCount,
		SessionCount: sessionCount,
		Storage: buildinfo.StorageSummary{
			CoreEngine:     st.CoreEngine,
			KVEngine:       st.KVEngine,
			AnalyticsName:  st.AnalyticsName,
			SearchName:     st.SearchName,
			ZvecActive:     st.ZvecActive,
			IndexedDocs:    st.IndexedDocs,
			BackupCount:    st.BackupCount,
			TotalDiskBytes: st.TotalDiskBytes(),
		},
	})
	if prevHash != "" {
		snap.Runtime.ExeSHA256 = prevHash
	}
	m.about.Snapshot = snap
	m.about.SnapshotLoaded = true
	if m.about.DepScope == "" {
		m.about.DepScope = "core"
	}
	m.about.UpdatedAt = time.Now()
	if !m.about.ExeHashLoaded && !m.about.ExeHashLoading {
		m.refreshAboutExeHashAsync()
	}
}

func (m *Controller) refreshAboutExeHashAsync() {
	if m.about.ExeHashLoading {
		return
	}
	exePath := strings.TrimSpace(m.about.Snapshot.Runtime.ExePath)
	if exePath == "" || m.isDemo() {
		m.about.ExeHashLoaded = true
		return
	}
	m.about.ExeHashLoading = true
	go func() {
		sum, err := buildinfo.ComputeFileSHA256(exePath)
		m.updateUI(func() {
			m.about.ExeHashLoading = false
			m.about.ExeHashLoaded = true
			if err == nil && sum != "" {
				m.about.Snapshot.Runtime.ExeSHA256 = sum
			}
		})
	}()
}

func (m *Controller) copyAboutDiagnostics() {
	m.ensureAboutSnapshotLoaded()
	md := m.about.Snapshot.FormatDiagnosticMarkdown()
	m.copyToClipboard(i18n.T("t_about_btn_copy_diag"), md)
}

func (m *Controller) copyAboutSummary() {
	m.ensureAboutSnapshotLoaded()
	s := m.about.Snapshot
	summary := fmt.Sprintf("AgentDeck %s | %s (%s/%s) | %s",
		s.DisplayVersion, s.Runtime.GoVersion, s.Runtime.GOOS, s.Runtime.GOARCH, firstNonEmpty(s.Host.OSName, runtime.GOOS))
	m.copyToClipboard(i18n.T("t_about_field_version"), summary)
}

func (m *Controller) openAboutURL(rawURL string) {
	u := strings.TrimSpace(rawURL)
	if u == "" {
		return
	}
	if m.openURLFn != nil {
		if err := m.openURLFn(u); err != nil {
			m.pushToast(i18n.T("t_common_open_dir_failed"), i18n.FormatError(err), "error")
		}
		return
	}
	if err := registry.OpenURL(u); err != nil {
		m.pushToast(i18n.T("t_common_open_dir_failed"), i18n.FormatError(err), "error")
	}
}

func (m *Controller) openAppExecutableFolder() {
	if m.isDemo() {
		m.pushToast(i18n.T("t_demo_mode_title"), i18n.T("t_demo_data_dir_notice"), "info")
		return
	}
	m.ensureAboutSnapshotLoaded()
	target := strings.TrimSpace(m.about.Snapshot.Runtime.ExePath)
	if target == "" {
		if p, err := os.Executable(); err == nil {
			target = p
		}
	}
	if target == "" {
		return
	}
	if err := registry.OpenInExplorer(target); err != nil {
		m.pushToast(i18n.T("t_common_open_dir_failed"), i18n.FormatError(err), "error")
	}
}

func (m *Controller) openAppLogsFolder() {
	if m.isDemo() {
		m.pushToast(i18n.T("t_demo_mode_title"), i18n.T("t_demo_data_dir_notice"), "info")
		return
	}
	dir := ""
	if m.host != nil {
		dir = strings.TrimSpace(m.host.Layout().LogsDir)
		if dir == "" && m.host.DataDir() != "" {
			dir = filepath.Join(m.host.DataDir(), "logs")
		}
	}
	if dir == "" {
		return
	}
	_ = os.MkdirAll(dir, 0o755)
	if err := registry.OpenInExplorer(dir); err != nil {
		m.pushToast(i18n.T("t_common_open_dir_failed"), i18n.FormatError(err), "error")
	}
}

func (m *Controller) filteredAboutDeps() []buildinfo.DependencyInfo {
	scope := m.about.DepScope
	if scope == "" {
		scope = "core"
	}
	if scope == "indirect" {
		q := strings.ToLower(strings.TrimSpace(m.about.DepSearch))
		out := make([]buildinfo.DependencyInfo, 0, len(m.about.Snapshot.Dependencies))
		for _, d := range m.about.Snapshot.Dependencies {
			if d.Direct {
				continue
			}
			if q != "" {
				hay := strings.ToLower(d.Path + " " + d.DisplayName + " " + d.Version + " " + d.Category + " " + d.License)
				if !strings.Contains(hay, q) {
					continue
				}
			}
			out = append(out, d)
		}
		return out
	}
	return m.about.Snapshot.FilteredDependencies(scope, m.about.DepSearch)
}

func aboutDepCategoryLabelKey(cat string) string {
	switch cat {
	case "ui":
		return "t_about_deps_cat_ui"
	case "storage":
		return "t_about_deps_cat_storage"
	case "terminal":
		return "t_about_deps_cat_terminal"
	case "network":
		return "t_about_deps_cat_network"
	case "config":
		return "t_about_deps_cat_config"
	case "system":
		return "t_about_deps_cat_system"
	default:
		return "t_about_deps_cat_other"
	}
}

func aboutModeLabel(s buildinfo.Snapshot) string {
	switch strings.ToLower(strings.TrimSpace(s.Runtime.BuildProfile)) {
	case "release":
		return i18n.T("t_about_profile_release")
	case "debug":
		return i18n.T("t_about_profile_debug")
	case "demo":
		return i18n.T("t_about_profile_demo")
	default:
		if s.DemoMode {
			return i18n.T("t_about_profile_demo")
		}
		if s.DevMode {
			return i18n.T("t_about_profile_dev")
		}
		return i18n.T("t_about_profile_release")
	}
}

// =========================================================================
// 加密配置迁移包（.agentdeck_bundle）与 WebDAV 无服务器云同步
// =========================================================================

func (m *Controller) exportSyncBundleAsync() {
	sb := &m.syncBundle
	if sb.ExportBusy {
		return
	}
	pass := strings.TrimSpace(sb.ExportPassphrase)
	if len(pass) < syncbundle.MinPassphraseLen {
		sb.ExportLastErr = i18n.Tf("t_sync_err_passphrase_short", i18n.Args{"min": syncbundle.MinPassphraseLen})
		m.pushToast(i18n.T("t_sync_bundle_toast_export_fail"), sb.ExportLastErr, "warning")
		return
	}
	if m.isDemo() {
		sb.ExportLastErr = ""
		sb.ExportLastPath = filepath.Join("demo://exports", fmt.Sprintf("agent_deck_%s%s", time.Now().Format("20060102_1504"), syncbundle.BundleFileExtension))
		sb.ExportLastSize = 18420
		m.seedDemoSyncBundlePreview()
		m.pushToast(
			i18n.T("t_sync_bundle_toast_export_ok"),
			i18n.Tf("t_sync_bundle_toast_export_demo", i18n.Args{"size": formatByteSize(sb.ExportLastSize)}),
			"success",
		)
		return
	}
	if m.host == nil {
		return
	}
	sb.ExportBusy = true
	sb.ExportLastErr = ""
	layout := m.host.Layout()
	cfg := m.cfg()
	includeSecrets := sb.ExportIncludeSecrets
	hostHint, _ := os.Hostname()
	outDir := layout.BackupsDir
	if strings.TrimSpace(outDir) == "" {
		outDir = m.host.DataDir()
	}
	outPath := filepath.Join(outDir, fmt.Sprintf("agent_deck_sync_%s%s", time.Now().Format("20060102_150405"), syncbundle.BundleFileExtension))

	go func() {
		payload, err := syncbundle.CollectBundleFromLayout(layout, cfg, syncbundle.ExportOptions{
			IncludeSecrets: includeSecrets,
			AppVersion:     updater.BuildVersion,
			MachineHint:    hostHint,
		})
		var blob []byte
		if err == nil {
			blob, err = syncbundle.SealBundle(payload, pass)
		}
		if err == nil {
			if mkErr := os.MkdirAll(filepath.Dir(outPath), 0o700); mkErr != nil {
				err = mkErr
			} else {
				err = appcfg.AtomicWriteFile(outPath, blob, 0o600)
			}
		}
		m.updateUI(func() {
			sb.ExportBusy = false
			if err != nil {
				sb.ExportLastErr = i18n.FormatError(err)
				m.pushToast(i18n.T("t_sync_bundle_toast_export_fail"), sb.ExportLastErr, "error")
				return
			}
			sb.ExportLastErr = ""
			sb.ExportLastPath = outPath
			sb.ExportLastSize = int64(len(blob))
			sb.ImportFilePath = outPath
			m.onImportFilePathChanged()
			m.pushToast(
				i18n.T("t_sync_bundle_toast_export_ok"),
				i18n.Tf("t_sync_bundle_last_export_label", i18n.Args{
					"path": fmt.Sprintf("%s (%s)", filepath.Base(outPath), formatByteSize(int64(len(blob)))),
				}),
				"success",
			)
		})
	}()
}

func (m *Controller) inspectSyncBundleAsync() {
	sb := &m.syncBundle
	if sb.ImportBusy {
		return
	}
	pass := strings.TrimSpace(sb.ImportPassphrase)
	if len(pass) < syncbundle.MinPassphraseLen {
		sb.ImportErr = i18n.Tf("t_sync_err_passphrase_short", i18n.Args{"min": syncbundle.MinPassphraseLen})
		m.pushToast(i18n.T("t_sync_bundle_toast_import_fail"), sb.ImportErr, "warning")
		return
	}
	if m.isDemo() {
		sb.ImportErr = ""
		m.seedDemoSyncBundlePreview()
		m.syncBundleModalOpen = true
		m.pushToast(i18n.T("t_sync_bundle_preview_title"), i18n.T("t_sync_webdav_toast_demo_pull"), "success")
		return
	}
	path := strings.TrimSpace(sb.ImportFilePath)
	var memBlob []byte
	if path == "" && len(sb.ImportRawBlob) > 0 {
		memBlob = sb.ImportRawBlob
	}
	if path == "" && len(memBlob) == 0 {
		sb.ImportErr = i18n.T("t_sync_err_bundle_empty")
		m.pushToast(i18n.T("t_sync_bundle_toast_import_fail"), sb.ImportErr, "warning")
		return
	}
	sb.cancelInFlightImportInspect()
	gen := sb.ImportInspectGen
	targetPath := path
	ctx, cancel := context.WithCancel(context.Background())
	sb.ImportInspectCancel = cancel
	sb.ImportBusy = true
	sb.ImportErr = ""
	openFn := sb.importOpenFn
	if openFn == nil {
		openFn = syncbundle.OpenBundle
	}
	go func() {
		defer cancel()
		if ctx.Err() != nil {
			return
		}
		var (
			blob []byte
			err  error
		)
		if targetPath != "" {
			blob, err = os.ReadFile(targetPath)
		} else {
			blob = memBlob
		}
		if ctx.Err() != nil {
			return
		}
		var payload syncbundle.BundlePayload
		if err == nil {
			payload, err = openFn(blob, pass)
		}
		if ctx.Err() != nil {
			return
		}
		m.updateUI(func() {
			if sb.ImportInspectGen != gen || strings.TrimSpace(sb.ImportFilePath) != targetPath {
				return
			}
			sb.ImportInspectCancel = nil
			sb.ImportBusy = false
			if err != nil {
				sb.ImportPayload = nil
				sb.ImportSummary = nil
				if targetPath != "" {
					sb.ImportRawBlob = nil
					sb.ImportBlobOrigin = ""
					sb.ImportBlobPath = ""
				}
				sb.ImportErr = i18n.FormatError(err)
				m.pushToast(i18n.T("t_sync_bundle_toast_import_fail"), sb.ImportErr, "error")
				return
			}
			sum := syncbundle.SummarizePayload(payload)
			sb.ImportRawBlob = blob
			if targetPath != "" {
				sb.ImportBlobOrigin = "file"
				sb.ImportBlobPath = targetPath
			} else {
				sb.ImportBlobOrigin = "webdav"
				sb.ImportBlobPath = ""
			}
			sb.ImportPayload = &payload
			sb.ImportSummary = &sum
			sb.ImportErr = ""
			m.syncBundleModalOpen = true
			m.pushToast(i18n.T("t_sync_bundle_preview_title"), firstNonEmpty(sum.MachineHint, sum.AppVersion), "success")
		})
	}()
}

func (m *Controller) applySyncBundleAsync() {
	sb := &m.syncBundle
	if sb.ImportApplying || sb.ImportPayload == nil {
		return
	}
	if !sb.ImportOpts.HasAnyCategory() {
		m.pushToast(i18n.T("t_sync_bundle_toast_apply_fail"), i18n.T("t_sync_bundle_err_no_category"), "warning")
		return
	}
	if m.isDemo() {
		sb.ImportLastReport = &syncbundle.ApplyReport{
			ConfigApplied:      sb.ImportOpts.ApplyConfig,
			ConfigProfiles:     3,
			SSHHosts:           4,
			ModelPricing:       12,
			HostsProfiles:      2,
			SFTPBookmarks:      5,
			CommandSnippets:    8,
			SessionAnnotations: 6,
		}
		m.syncBundleModalOpen = false
		m.pushToast(i18n.T("t_sync_bundle_toast_apply_ok"), i18n.T("t_sync_bundle_toast_apply_demo"), "success")
		return
	}
	if m.host == nil {
		return
	}
	sb.ImportApplying = true
	layout := m.host.Layout()
	cfgPath := m.host.ConfigPath()
	payload := *sb.ImportPayload
	opts := sb.ImportOpts
	opts.MaxSnapshots = m.cfg().EffectiveMaxSnapshots()

	go func() {
		rep, err := syncbundle.ApplyBundleToLayout(layout, payload, opts)
		var reloaded *appcfg.Config
		if err == nil && rep.ConfigApplied && cfgPath != "" {
			if lr, cerr := appcfg.Load(cfgPath); cerr == nil {
				cCopy := lr.Config
				reloaded = &cCopy
			}
		}
		m.updateUI(func() {
			sb.ImportApplying = false
			if err != nil {
				sb.ImportErr = i18n.FormatError(err)
				m.pushToast(i18n.T("t_sync_bundle_toast_apply_fail"), sb.ImportErr, "error")
				return
			}
			repCopy := rep
			sb.ImportLastReport = &repCopy
			m.syncBundleModalOpen = false
			if reloaded != nil {
				m.updateConfig(func(c *appcfg.Config) { *c = *reloaded })
			}
			if m.host != nil {
				m.host.RefreshAll()
			}
			totalItems := rep.ConfigProfiles + rep.SSHHosts + rep.ModelPricing +
				rep.HostsProfiles + rep.SFTPBookmarks + rep.CommandSnippets + rep.SessionAnnotations
			if rep.ConfigApplied {
				totalItems++
			}
			m.pushToast(
				i18n.T("t_sync_bundle_toast_apply_ok"),
				i18n.Tf("t_sync_bundle_toast_apply_ok_desc", i18n.Args{
					"items": totalItems,
				}),
				"success",
			)
		})
	}()
}

func (m *Controller) ensureWebDAVPasswordLoaded() {
	sb := &m.syncBundle
	if sb.WebDAVPasswordLoaded || m.isDemo() || m.host == nil {
		sb.WebDAVPasswordLoaded = true
		return
	}
	sb.WebDAVPasswordLoaded = true
	dataDir := m.host.DataDir()
	go func() {
		pw, err := syncbundle.LoadWebDAVPassword(dataDir)
		m.updateUI(func() {
			if err == nil && !sb.WebDAVPasswordDirty {
				sb.WebDAVPassword = pw
			}
		})
	}()
}

func (m *Controller) saveWebDAVPasswordAsync() {
	sb := &m.syncBundle
	if m.isDemo() || m.host == nil {
		sb.WebDAVPasswordDirty = false
		return
	}
	dataDir := m.host.DataDir()
	pw := sb.WebDAVPassword
	sb.WebDAVPasswordDirty = false
	go func() {
		_ = syncbundle.SaveWebDAVPassword(dataDir, pw)
	}()
}

func (m *Controller) testWebDAVSyncAsync() {
	sb := &m.syncBundle
	if sb.WebDAVBusy {
		return
	}
	if m.isDemo() {
		sb.WebDAVStatusOK = true
		sb.WebDAVStatus = i18n.T("t_sync_webdav_toast_test_ok")
		m.pushToast(i18n.T("t_sync_webdav_toast_test_ok"), sb.WebDAVStatus, "success")
		return
	}
	cfg := m.cfg().WebDAVSync
	pw := sb.WebDAVPassword
	if sb.WebDAVPasswordDirty {
		m.saveWebDAVPasswordAsync()
	}
	sb.WebDAVBusy = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		res, err := syncbundle.TestWebDAV(ctx, cfg, pw)
		m.updateUI(func() {
			sb.WebDAVBusy = false
			if err != nil {
				sb.WebDAVStatusOK = false
				sb.WebDAVStatus = i18n.FormatError(err)
				m.pushToast(i18n.T("t_sync_webdav_toast_test_fail"), sb.WebDAVStatus, "error")
				return
			}
			resCopy := res
			sb.WebDAVLastProbe = &resCopy
			sb.WebDAVStatusOK = res.Reachable
			sb.WebDAVStatus = fmt.Sprintf("HTTP %d · %dms", res.StatusCode, res.LatencyMs)
			m.pushToast(i18n.T("t_sync_webdav_toast_test_ok"), sb.WebDAVStatus, "success")
		})
	}()
}

func (m *Controller) pushWebDAVBundleAsync() {
	sb := &m.syncBundle
	if sb.WebDAVBusy {
		return
	}
	pass := strings.TrimSpace(sb.ExportPassphrase)
	if len(pass) < syncbundle.MinPassphraseLen {
		m.pushToast(i18n.T("t_sync_webdav_toast_push_fail"), i18n.Tf("t_sync_err_passphrase_short", i18n.Args{"min": syncbundle.MinPassphraseLen}), "warning")
		return
	}
	if m.isDemo() {
		sb.WebDAVStatusOK = true
		sb.WebDAVStatus = i18n.T("t_sync_webdav_toast_demo_push")
		m.pushToast(i18n.T("t_sync_webdav_toast_push_ok"), sb.WebDAVStatus, "success")
		return
	}
	if m.host == nil {
		return
	}
	if sb.WebDAVPasswordDirty {
		m.saveWebDAVPasswordAsync()
	}
	sb.WebDAVBusy = true
	layout := m.host.Layout()
	cfg := m.cfg()
	pw := sb.WebDAVPassword
	includeSecrets := sb.ExportIncludeSecrets
	expectedETag := sb.WebDAVLastETag
	hostHint, _ := os.Hostname()

	go func() {
		payload, err := syncbundle.CollectBundleFromLayout(layout, cfg, syncbundle.ExportOptions{
			IncludeSecrets: includeSecrets,
			AppVersion:     updater.BuildVersion,
			MachineHint:    hostHint,
		})
		var blob []byte
		if err == nil {
			blob, err = syncbundle.SealBundle(payload, pass)
		}
		var etag string
		if err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			etag, err = syncbundle.PushWebDAVBundle(ctx, cfg.WebDAVSync, pw, blob, expectedETag)
		}
		m.updateUI(func() {
			sb.WebDAVBusy = false
			if err != nil {
				sb.WebDAVStatusOK = false
				sb.WebDAVStatus = i18n.FormatError(err)
				m.pushToast(i18n.T("t_sync_webdav_toast_push_fail"), sb.WebDAVStatus, "error")
				return
			}
			sb.WebDAVLastETag = etag
			sb.WebDAVStatusOK = true
			sb.WebDAVStatus = formatByteSize(int64(len(blob)))
			m.pushToast(i18n.T("t_sync_webdav_toast_push_ok"), sb.WebDAVStatus, "success")
		})
	}()
}

func (m *Controller) pullWebDAVBundleAsync() {
	sb := &m.syncBundle
	if sb.WebDAVBusy {
		return
	}
	pass := strings.TrimSpace(sb.ImportPassphrase)
	if pass == "" {
		pass = strings.TrimSpace(sb.ExportPassphrase)
	}
	if len(pass) < syncbundle.MinPassphraseLen {
		m.pushToast(i18n.T("t_sync_webdav_toast_pull_fail"), i18n.Tf("t_sync_err_passphrase_short", i18n.Args{"min": syncbundle.MinPassphraseLen}), "warning")
		return
	}
	if m.isDemo() {
		m.seedDemoSyncBundlePreview()
		m.syncBundleModalOpen = true
		sb.WebDAVStatusOK = true
		sb.WebDAVStatus = i18n.T("t_sync_webdav_toast_demo_pull")
		m.pushToast(i18n.T("t_sync_webdav_toast_pull_ready"), sb.WebDAVStatus, "success")
		return
	}
	if m.host == nil {
		return
	}
	if sb.WebDAVPasswordDirty {
		m.saveWebDAVPasswordAsync()
	}
	sb.clearImportPreview()
	m.syncBundleModalOpen = false
	gen := sb.ImportInspectGen
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	sb.ImportInspectCancel = cancel
	sb.ImportPullActive = true
	sb.WebDAVBusy = true
	cfg := m.cfg().WebDAVSync
	pw := sb.WebDAVPassword

	go func() {
		defer cancel()
		blob, etag, notFound, err := syncbundle.PullWebDAVBundle(ctx, cfg, pw)
		var payload syncbundle.BundlePayload
		if err == nil && !notFound {
			payload, err = syncbundle.OpenBundle(blob, pass)
		}
		m.updateUI(func() {
			if sb.ImportInspectGen != gen {
				return
			}
			sb.ImportInspectCancel = nil
			sb.ImportPullActive = false
			sb.WebDAVBusy = false
			if err != nil {
				sb.WebDAVStatusOK = false
				sb.WebDAVStatus = i18n.FormatError(err)
				m.pushToast(i18n.T("t_sync_webdav_toast_pull_fail"), sb.WebDAVStatus, "error")
				return
			}
			if notFound {
				sb.WebDAVStatusOK = false
				sb.WebDAVStatus = i18n.T("t_sync_webdav_toast_pull_not_found")
				m.pushToast(i18n.T("t_sync_webdav_toast_pull_fail"), sb.WebDAVStatus, "warning")
				return
			}
			sum := syncbundle.SummarizePayload(payload)
			sb.WebDAVLastETag = etag
			sb.ImportFilePath = ""
			sb.ImportRawBlob = blob
			sb.ImportBlobOrigin = "webdav"
			sb.ImportBlobPath = ""
			sb.ImportPayload = &payload
			sb.ImportSummary = &sum
			sb.ImportPassphrase = pass
			sb.ImportErr = ""
			sb.WebDAVStatusOK = true
			sb.WebDAVStatus = formatByteSize(int64(len(blob)))
			m.syncBundleModalOpen = true
			m.pushToast(i18n.T("t_sync_webdav_toast_pull_ready"), sb.WebDAVStatus, "success")
		})
	}()
}

// =========================================================================
// 演示数据填充
// =========================================================================

func (m *Controller) loadDemoData() {
	m.syncWindowSizeInputs()
	m.ensureSystemFontsLoaded(false)
	m.seedDemoBackups()
	m.refreshStorageStatsAsync()
	m.seedDemoChangeLogs()
	m.initTelemetry()
	if m.telemetry != nil {
		role := m.cfg().NormalizedUserRole()
		if role == "" {
			role = "ai_coder"
		}
		m.telemetry.SeedDemoStats(role)
		m.invalidateTelemetrySnapCache()
	}
	m.refreshAboutSnapshot()
}

func (m *Controller) seedDemoBackups() {
	now := time.Now().UTC()
	m.backups = []storage.BackupInfo{
		{
			ID:         "bk-20261204-093000-manual",
			Reason:     "manual",
			AppVersion: updater.BuildVersion,
			CreatedAt:  now.Add(-3 * time.Hour),
			TotalBytes: 2890 * 1024,
			DirPath:    "demo://backups/bk-20261204-093000-manual",
			Files: []storage.BackupFileDigest{
				{RelPath: "config/app.json", Size: 20480},
				{RelPath: "core/meta.db", Size: 1480 * 1024},
				{RelPath: "analytics/metrics.duckdb", Size: 1390 * 1024},
			},
		},
		{
			ID:         "bk-20261203-211500-pre_update",
			Reason:     "pre_update_to_v" + strings.TrimPrefix(updater.BuildVersion, "v"),
			AppVersion: updater.BuildVersion,
			CreatedAt:  now.Add(-26 * time.Hour),
			TotalBytes: 2640 * 1024,
			DirPath:    "demo://backups/bk-20261203-211500-pre_update",
			Files: []storage.BackupFileDigest{
				{RelPath: "config/app.json", Size: 19200},
				{RelPath: "core/meta.db", Size: 1320 * 1024},
			},
		},
	}
	m.backupsLoaded = true
}

func (m *Controller) seedDemoChangeLogs() {
	now := time.Now().UTC()
	m.changeLogs = []appcfg.ChangeRecord{
		{
			ID:           "demo-chg-1",
			Timestamp:    now.Add(-14 * time.Minute),
			Category:     "agent_config",
			Action:       i18n.T("t_history_filter_config"),
			ActionCode:   "save_config",
			AgentID:      "claude_code",
			AgentName:    "Claude Code",
			EnvID:        "windows",
			EnvLabel:     "Windows",
			TargetPath:   `C:\Users\demo\.claude\settings.json`,
			SnapshotPath: `demo://snapshots/claude_settings_1.json`,
			Summary:      "Updated ANTHROPIC_BASE_URL & default model",
			AddedLines:   4,
			RemovedLines: 2,
			DiffPreview:  "-  \"model\": \"claude-sonnet-4-20250514\"\n+  \"model\": \"claude-opus-4-1\"\n+  \"maxOutputTokens\": 16384",
			CanRollback:  true,
		},
		{
			ID:           "demo-chg-2",
			Timestamp:    now.Add(-55 * time.Minute),
			Category:     "mcp_sync",
			Action:       i18n.T("t_history_filter_mcp"),
			ActionCode:   "mcp_sync",
			AgentID:      "codex",
			AgentName:    "Codex CLI",
			EnvID:        "wsl:Ubuntu",
			EnvLabel:     "WSL · Ubuntu",
			TargetPath:   `/home/demo/.codex/config.toml`,
			SnapshotPath: `demo://snapshots/codex_config_2.toml`,
			Summary:      "Synced 3 MCP servers (context7, playwright, filesystem)",
			AddedLines:   18,
			RemovedLines: 3,
			DiffPreview:  "+[mcp_servers.context7]\n+command = \"npx\"\n+args = [\"-y\", \"@upstash/context7-mcp\"]",
			CanRollback:  true,
		},
		{
			ID:           "demo-chg-3",
			Timestamp:    now.Add(-4 * time.Hour),
			Category:     "rule_edit",
			Action:       i18n.T("t_history_filter_rule"),
			ActionCode:   "rule_save",
			AgentID:      "claude_code",
			AgentName:    "Claude Code",
			EnvID:        "windows",
			EnvLabel:     "Windows",
			TargetPath:   `C:\Users\demo\.claude\CLAUDE.md`,
			SnapshotPath: `demo://snapshots/claude_md_3.md`,
			Summary:      "Synced modular architecture boundary checklist",
			AddedLines:   12,
			RemovedLines: 0,
			DiffPreview:  "+## Modular Boundary Rules\n+- L3 modules must not import sibling modules",
			CanRollback:  true,
		},
	}
	if m.selectedChangeID == "" && len(m.changeLogs) > 0 {
		m.selectedChangeID = m.changeLogs[0].ID
	}
}

func (m *Controller) seedDemoSyncBundlePreview() {
	sb := &m.syncBundle
	now := time.Now().UTC()
	payload := syncbundle.BundlePayload{
		SchemaVersion:  syncbundle.CurrentSchemaVersion,
		AppVersion:     updater.BuildVersion,
		CreatedAt:      now,
		MachineHint:    "WORKSTATION-DEMO",
		IncludeSecrets: true,
	}
	sum := syncbundle.BundleSummary{
		SchemaVersion:          syncbundle.CurrentSchemaVersion,
		AppVersion:             updater.BuildVersion,
		CreatedAt:              now,
		MachineHint:            "WORKSTATION-DEMO",
		IncludeSecrets:         true,
		HasConfig:              true,
		GatewayUpstreamCount:   3,
		MCPServerCount:         4,
		CustomConfigCount:      2,
		ProviderProfileCount:   5,
		ConfigProfileCount:     3,
		SSHHostCount:           4,
		ModelPricingCount:      12,
		HostsProfileCount:      2,
		SFTPBookmarkCount:      5,
		CommandSnippetCount:    8,
		SessionAnnotationCount: 6,
	}
	sb.ImportPayload = &payload
	sb.ImportSummary = &sum
}

// =========================================================================
// 通用纯函数工具
// =========================================================================

func generateGatewayAuthToken() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return "adk_" + hex.EncodeToString(b[:])
}

func formatByteSize(bytes int64) string {
	if bytes <= 0 {
		return "0 B"
	}
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case bytes >= gb:
		return fmt.Sprintf("%.2f GB", float64(bytes)/float64(gb))
	case bytes >= mb:
		return fmt.Sprintf("%.1f MB", float64(bytes)/float64(mb))
	case bytes >= kb:
		return fmt.Sprintf("%.0f KB", float64(bytes)/float64(kb))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

func formatBackupReason(reason string) string {
	r := strings.TrimSpace(reason)
	switch {
	case r == "" || r == "manual":
		return i18n.T("t_settings_backup_reason_manual")
	case strings.HasPrefix(r, "pre_update"):
		return i18n.T("t_settings_backup_reason_upgrade")
	case strings.HasPrefix(r, "pre_restore"):
		return i18n.T("t_settings_backup_reason_pre_restore")
	default:
		return r
	}
}

func roleTitleKeyFor(roleID string) string {
	for _, r := range allUserRoles {
		if r.ID == roleID {
			return r.TitleKey
		}
	}
	return "t_heatmap_role_unset"
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func formatCountBadge(n int) string {
	if n > 99 {
		return "99+"
	}
	return strconv.Itoa(n)
}

func formatDwellDuration(sec int64) string {
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	if sec < 3600 {
		return fmt.Sprintf("%dm %ds", sec/60, sec%60)
	}
	return fmt.Sprintf("%dh %dm", sec/3600, (sec%3600)/60)
}

func sortedModuleDwell(dwell map[string]int64) []struct {
	Module string
	Sec    int64
} {
	type item struct {
		Module string
		Sec    int64
	}
	out := make([]struct {
		Module string
		Sec    int64
	}, 0, len(dwell))
	for k, v := range dwell {
		if v <= 0 {
			continue
		}
		out = append(out, struct {
			Module string
			Sec    int64
		}{Module: k, Sec: v})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Sec != out[j].Sec {
			return out[i].Sec > out[j].Sec
		}
		return out[i].Module < out[j].Module
	})
	_ = item{}
	return out
}

// 占位引用避免 json 包在未来拓展前未使用
var _ = json.Valid
