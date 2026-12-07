package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	envmgr "agent_deck/internal/modules/env_manager"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// wslGovernorState 承载 WSL2 全生命周期治理中心子页签状态
type wslGovernorState struct {
	Loaded       bool
	Loading      bool
	Saving       bool
	Config       envmgr.WSLConfig
	MemoryDraft  string
	ProcDraft    string
	SwapDraft    string
	NetDraft     string
	ReclaimDraft string
	SparseDraft  string
	DNSDraft     string
	LastSnapPath string
	Distros      []envmgr.WSLDistroRuntime
	TargetDir     string
	Err           string
	DraftSyncSeq  uint64
	TargetPickSeq uint64
	Runner        uistore.LatestRunner
}

func newWSLGovernorState() wslGovernorState {
	return wslGovernorState{
		TargetDir: `D:\WSL`,
	}
}

type wslGovLoadResult struct {
	cfg     envmgr.WSLConfig
	distros []envmgr.WSLDistroRuntime
	errText string
}

func (m *Module) ensureWSL2GovernorLoaded() {
	if m.wsl.Loaded || m.wsl.Loading {
		return
	}
	m.RefreshWSL2GovernorAsync(false)
}

func (m *Module) syncWSL2DraftsFromConfig(cfg envmgr.WSLConfig) {
	m.wsl.Config = cfg
	m.wsl.MemoryDraft = cfg.Memory
	m.wsl.ProcDraft = cfg.Processors
	m.wsl.SwapDraft = cfg.Swap
	m.wsl.NetDraft = cfg.NetworkingMode
	m.wsl.ReclaimDraft = cfg.AutoMemoryReclaim
	m.wsl.SparseDraft = cfg.SparseVHD
	m.wsl.DNSDraft = cfg.DNSTunneling
	m.wsl.DraftSyncSeq++
}

// RefreshWSL2GovernorAsync 异步加载 .wslconfig 与 WSL2 发行版 VHDX 运行态
func (m *Module) RefreshWSL2GovernorAsync(notify bool) {
	if m.isDemo() {
		if !m.wsl.Loaded {
			cfg := envmgr.WSLConfig{
				Memory:            "8GB",
				Processors:        "6",
				Swap:              "4GB",
				NetworkingMode:    "mirrored",
				AutoMemoryReclaim: "gradual",
				SparseVHD:         "true",
				DNSTunneling:      "true",
				ConfigPath:        `C:\Users\demo\.wslconfig`,
				Exists:            true,
			}
			m.syncWSL2DraftsFromConfig(cfg)
			m.wsl.Distros = []envmgr.WSLDistroRuntime{
				{
					Name:          "Ubuntu-24.04",
					State:         "Running",
					Version:       2,
					IsDefault:     true,
					BasePath:      `C:\Users\demo\AppData\Local\Packages\CanonicalGroupLimited.Ubuntu24.04\LocalState`,
					VHDXPath:      `C:\Users\demo\AppData\Local\Packages\CanonicalGroupLimited.Ubuntu24.04\LocalState\ext4.vhdx`,
					VHDXSizeBytes: 18*1024*1024*1024 + 420*1024*1024,
					VHDXExists:    true,
				},
				{
					Name:          "Debian",
					State:         "Stopped",
					Version:       2,
					IsDefault:     false,
					BasePath:      `D:\WSL\Debian`,
					VHDXPath:      `D:\WSL\Debian\ext4.vhdx`,
					VHDXSizeBytes: 4*1024*1024*1024 + 180*1024*1024,
					VHDXExists:    true,
				},
			}
			m.wsl.Loaded = true
		}
		if notify {
			m.toast(i18n.T("t_sysops_wsl_title"), i18n.T("t_nav_demo_badge"), "info")
		}
		return
	}

	m.wsl.Loading = true
	m.wsl.Err = ""
	cfgPath := envmgr.DefaultWSLConfigPath()
	uistore.RunLatest(
		&m.wsl.Runner,
		context.Background(),
		m.updateUI,
		func(ctx context.Context) wslGovLoadResult {
			cfg, cfgErr := envmgr.LoadWSLConfig(cfgPath)
			distros, dErr := envmgr.ListWSLDistroRuntime(ctx)
			var errText string
			if cfgErr != nil {
				errText = cfgErr.Error()
			} else if dErr != nil && len(distros) == 0 {
				errText = dErr.Error()
			}
			return wslGovLoadResult{
				cfg:     cfg,
				distros: distros,
				errText: errText,
			}
		},
		func(res wslGovLoadResult) {
			m.wsl.Loading = false
			m.wsl.Loaded = true
			m.wsl.Err = res.errText
			m.syncWSL2DraftsFromConfig(res.cfg)
			m.wsl.Distros = res.distros
			if notify && res.errText == "" {
				m.toast(i18n.T("t_sysops_wsl_title"), i18n.T("t_sysops_wsl_btn_refresh"), "info")
			}
		},
	)
}

func (m *Module) buildDraftWSLConfig() envmgr.WSLConfig {
	cfg := m.wsl.Config
	cfg.Memory = strings.TrimSpace(m.wsl.MemoryDraft)
	cfg.Processors = strings.TrimSpace(m.wsl.ProcDraft)
	cfg.Swap = strings.TrimSpace(m.wsl.SwapDraft)
	cfg.NetworkingMode = strings.TrimSpace(m.wsl.NetDraft)
	cfg.AutoMemoryReclaim = strings.TrimSpace(m.wsl.ReclaimDraft)
	cfg.SparseVHD = strings.TrimSpace(m.wsl.SparseDraft)
	cfg.DNSTunneling = strings.TrimSpace(m.wsl.DNSDraft)
	if cfg.ConfigPath == "" {
		cfg.ConfigPath = envmgr.DefaultWSLConfigPath()
	}
	return cfg
}

// RequestSaveWSLConfig 校验草稿并弹出确认框，确认后快照备份并写入 .wslconfig
func (m *Module) RequestSaveWSLConfig() {
	if m.wsl.Saving {
		return
	}
	cfg := m.buildDraftWSLConfig()
	if err := envmgr.ValidateWSLConfig(cfg); err != nil {
		m.toast(i18n.T("t_sysops_wsl_toast_save_failed"), i18n.FormatError(err), "error")
		return
	}
	summary := fmt.Sprintf(
		"memory=%s, processors=%s, swap=%s, networkingMode=%s, autoMemoryReclaim=%s, sparseVhd=%s, dnsTunneling=%s",
		firstNonEmpty(cfg.Memory, "-"),
		firstNonEmpty(cfg.Processors, "-"),
		firstNonEmpty(cfg.Swap, "-"),
		firstNonEmpty(cfg.NetworkingMode, "-"),
		firstNonEmpty(cfg.AutoMemoryReclaim, "-"),
		firstNonEmpty(cfg.SparseVHD, "-"),
		firstNonEmpty(cfg.DNSTunneling, "-"),
	)
	m.confirm(host.ConfirmSpec{
		Title: i18n.T("t_sysops_wsl_confirm_save_title"),
		Message: i18n.Tf("t_sysops_wsl_confirm_save_msg", i18n.Args{
			"path":    cfg.ConfigPath,
			"summary": summary,
		}),
		ConfirmLabel: i18n.T("t_sysops_wsl_btn_save"),
		Danger:       false,
		OnConfirm: func() {
			m.saveWSLConfigAsync(cfg)
		},
	})
}

func (m *Module) saveWSLConfigAsync(cfg envmgr.WSLConfig) {
	if m.isDemo() {
		m.wsl.Config = cfg
		m.wsl.Config.Exists = true
		m.wsl.LastSnapPath = "demo://wslconfig/prev"
		m.toast(
			i18n.T("t_sysops_wsl_toast_saved"),
			i18n.Tf("t_sysops_wsl_toast_saved_desc", i18n.Args{"path": cfg.ConfigPath}),
			"success",
		)
		return
	}
	m.wsl.Saving = true
	snapDir := m.snapDir()
	dataDir := m.dataDir()
	maxSnaps := m.cfg().EffectiveMaxSnapshots()
	go func() {
		meta, err := envmgr.SaveWSLConfig(cfg.ConfigPath, cfg, snapDir, maxSnaps)
		var savedRec *appcfg.ChangeRecord
		if err == nil && dataDir != "" {
			rec, _ := appcfg.AppendChangeLog(dataDir, appcfg.ChangeRecord{
				Category:     "env",
				Action:       "wslconfig_save",
				ActionCode:   "wslconfig_save",
				AgentID:      "wsl_config",
				AgentName:    "WSL2",
				TargetPath:   cfg.ConfigPath,
				SnapshotPath: meta.SnapPath,
				Summary:      "Update .wslconfig",
				CanRollback:  meta.SnapPath != "",
			})
			savedRec = &rec
		}
		m.updateUI(func() {
			m.wsl.Saving = false
			if savedRec != nil && m.host != nil {
				m.host.RecordChange(*savedRec)
			}
			if err != nil {
				m.toast(i18n.T("t_sysops_wsl_toast_save_failed"), i18n.FormatError(err), "error")
				return
			}
			if meta.SnapPath != "" {
				m.wsl.LastSnapPath = meta.SnapPath
			}
			m.syncWSL2DraftsFromConfig(cfg)
			m.wsl.Config.Exists = true
			m.toast(
				i18n.T("t_sysops_wsl_toast_saved"),
				i18n.Tf("t_sysops_wsl_toast_saved_desc", i18n.Args{"path": cfg.ConfigPath}),
				"success",
			)
		})
	}()
}

// RequestRollbackWSLConfig 确认后回滚最近一次 .wslconfig 快照
func (m *Module) RequestRollbackWSLConfig() {
	if m.wsl.LastSnapPath == "" || m.wsl.Saving {
		return
	}
	m.confirm(host.ConfirmSpec{
		Title:        i18n.T("t_sysops_wsl_confirm_rollback_title"),
		Message:      i18n.T("t_sysops_wsl_confirm_rollback_msg"),
		ConfirmLabel: i18n.T("t_sysops_wsl_btn_rollback"),
		Danger:       false,
		OnConfirm: func() {
			m.rollbackWSLConfigAsync()
		},
	})
}

func (m *Module) rollbackWSLConfigAsync() {
	if m.isDemo() {
		m.wsl.LastSnapPath = ""
		m.toast(i18n.T("t_sysops_wsl_title"), i18n.T("t_sysops_wsl_toast_rollback_done"), "success")
		return
	}
	snapPath := m.wsl.LastSnapPath
	cfgPath := m.wsl.Config.ConfigPath
	if cfgPath == "" {
		cfgPath = envmgr.DefaultWSLConfigPath()
	}
	snapDir := m.snapDir()
	maxSnaps := m.cfg().EffectiveMaxSnapshots()
	m.wsl.Saving = true
	go func() {
		err := appcfg.RestoreSnapshot(snapDir, "wsl_config", snapPath, cfgPath, maxSnaps)
		var reloaded envmgr.WSLConfig
		if err == nil {
			reloaded, _ = envmgr.LoadWSLConfig(cfgPath)
		}
		m.updateUI(func() {
			m.wsl.Saving = false
			if err != nil {
				m.toast(i18n.T("t_sysops_wsl_toast_save_failed"), i18n.FormatError(err), "error")
				return
			}
			m.syncWSL2DraftsFromConfig(reloaded)
			m.toast(i18n.T("t_sysops_wsl_title"), i18n.T("t_sysops_wsl_toast_rollback_done"), "success")
		})
	}()
}

// PickWSLTargetDir 打开系统目录选择器设置导出/迁移目标目录
func (m *Module) PickWSLTargetDir() {
	if m.isDemo() || m.disableDesktop() {
		return
	}
	var parent *mygo.Window
	if m.host != nil {
		parent = m.host.Window()
	}
	title := i18n.T("t_sysops_wsl_btn_pick_dir")
	go func() {
		dirs, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:    parent,
			Title:     title,
			Directory: true,
		})
		if err != nil || len(dirs) == 0 {
			return
		}
		picked := strings.TrimSpace(dirs[0])
		if picked == "" {
			return
		}
		m.updateUI(func() {
			m.wsl.TargetDir = picked
			m.wsl.TargetPickSeq++
		})
	}()
}

// RequestWSLShutdown 弹窗确认后执行 wsl --shutdown
func (m *Module) RequestWSLShutdown() {
	cmd := envmgr.BuildWSLShutdownCmd()
	m.confirm(host.ConfirmSpec{
		Title:        i18n.T("t_sysops_wsl_confirm_shutdown_title"),
		Message:      i18n.T("t_sysops_wsl_confirm_shutdown_msg"),
		ConfirmLabel: i18n.T("t_sysops_wsl_btn_shutdown"),
		Danger:       true,
		OnConfirm: func() {
			m.runInstallCommandInTerminal(i18n.T("t_sysops_wsl_btn_shutdown"), cmd, m.windowsHostEnv(), false)
		},
	})
}

// RequestWSLExportDistro 弹窗确认后在终端安全导出指定 WSL 发行版镜像
func (m *Module) RequestWSLExportDistro(distro string) {
	targetDir := strings.TrimSpace(m.wsl.TargetDir)
	if targetDir == "" {
		m.toast(i18n.T("t_sysops_wsl_title"), i18n.T("t_sysops_wsl_need_target_dir"), "warning")
		return
	}
	tarPath := strings.TrimRight(targetDir, `\/`) + `\` + distro + "_" + time.Now().Format("20060102") + ".tar"
	cmd := envmgr.BuildWSLExportCmd(distro, tarPath)
	if cmd == "" {
		m.toast(i18n.T("t_sysops_wsl_title"), i18n.T("t_sysops_wsl_need_target_dir"), "error")
		return
	}
	m.confirm(host.ConfirmSpec{
		Title: i18n.Tf("t_sysops_wsl_confirm_export_title", i18n.Args{"distro": distro}),
		Message: i18n.Tf("t_sysops_wsl_confirm_export_msg", i18n.Args{
			"distro": distro,
			"cmd":    cmd,
		}),
		ConfirmLabel: i18n.T("t_sysops_wsl_btn_export"),
		Danger:       false,
		OnConfirm: func() {
			m.runInstallCommandInTerminal(
				i18n.Tf("t_sysops_wsl_term_export_title", i18n.Args{"distro": distro}),
				cmd,
				m.windowsHostEnv(),
				false,
			)
		},
	})
}

// RequestWSLMigrateDistro 弹窗确认后在终端将指定 WSL 发行版迁移至目标磁盘目录
func (m *Module) RequestWSLMigrateDistro(distro string) {
	targetDir := strings.TrimSpace(m.wsl.TargetDir)
	if targetDir == "" {
		m.toast(i18n.T("t_sysops_wsl_title"), i18n.T("t_sysops_wsl_need_target_dir"), "warning")
		return
	}
	subDir := strings.TrimRight(targetDir, `\/`) + `\` + distro
	plan, err := envmgr.BuildWSLMigratePlan(distro, subDir)
	if err != nil {
		m.toast(i18n.T("t_sysops_wsl_title"), i18n.FormatError(err), "error")
		return
	}
	m.confirm(host.ConfirmSpec{
		Title: i18n.Tf("t_sysops_wsl_confirm_migrate_title", i18n.Args{"distro": distro}),
		Message: i18n.Tf("t_sysops_wsl_confirm_migrate_msg", i18n.Args{
			"distro": distro,
			"dir":    plan.TargetDir,
			"tar":    plan.ExportTarPath,
			"cmd":    plan.Command,
		}),
		ConfirmLabel: i18n.T("t_sysops_wsl_btn_migrate"),
		Danger:       true,
		OnConfirm: func() {
			m.runInstallCommandInTerminal(
				i18n.Tf("t_sysops_wsl_term_migrate_title", i18n.Args{"distro": distro}),
				plan.Command,
				m.windowsHostEnv(),
				false,
			)
		},
	})
}

type wslChoice struct {
	val   string
	label string
}

type wslGovViewKey struct {
	rev          uint64
	loading      bool
	saving       bool
	errText      string
	lastSnap     string
	netDraft     string
	reclaimDraft string
	sparseDraft  string
	dnsDraft     string
	distroCnt    int
	locale       string
}

func (m *Module) renderEnvWSL2GovernorSubTab(p uikit.Palette, _ envscan.Environment) {
	m.ensureWSL2GovernorLoaded()

	wslKey := func() wslGovViewKey {
		m.bodyRev.Track()
		return wslGovViewKey{
			rev:          m.bodyRev.Peek(),
			loading:      m.wsl.Loading,
			saving:       m.wsl.Saving,
			errText:      m.wsl.Err,
			lastSnap:     m.wsl.LastSnapPath,
			netDraft:     m.wsl.NetDraft,
			reclaimDraft: m.wsl.ReclaimDraft,
			sparseDraft:  m.wsl.SparseDraft,
			dnsDraft:     m.wsl.DNSDraft,
			distroCnt:    len(m.wsl.Distros),
			locale:       i18n.Active(),
		}
	}

	ui.ScrollView().Key("env-wsl-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Selectable().Style(s.Gap(11), s.Padding(0, 2, 16, 0)).Children(func() {
			// 顶部态势与安全关机条 + 错误提示
			ui.DynamicOn(wslKey, func(wk wslGovViewKey) {
				ui.Row().Style(s.Width(s.Fill), s.Padding(11, 15), s.Gap(12), s.Radius(11), s.Align(s.Center), s.Wrap(true), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
					ui.Icon(uikit.IconTerminal).Style(uikit.SizeAttr(18, 18), s.TextColor(p.Accent), s.NoShrink(true))
					ui.Column().Style(s.Grow(1), s.MinWidth(220), s.Gap(2)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
							ui.Text(i18n.T("t_sysops_wsl_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
							if wk.loading {
								uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_env_badge_scanning_short"))
							}
						})
						ui.Text(i18n.T("t_sysops_wsl_desc")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
					})
					ui.Row().Style(s.Gap(6), s.NoShrink(true), s.Align(s.Center), s.Wrap(true)).Children(func() {
						uikit.RenderPillButton(p, "wslgov-refresh", uikit.IconRefresh, i18n.T("t_sysops_wsl_btn_refresh"), wk.loading, func() {
							m.RefreshWSL2GovernorAsync(true)
						})
						uikit.RenderDangerAction(p, "wslgov-shutdown", uikit.IconStop, i18n.T("t_sysops_wsl_btn_shutdown"), func() {
							m.RequestWSLShutdown()
						})
					})
				})

				if wk.errText != "" {
					ui.Row().Style(s.Width(s.Fill), s.Padding(8, 12), s.Gap(8), s.Radius(8), s.Background(p.WarningSoft), s.BorderWidth(1), s.BorderColor(p.Warning.Alpha(0.35)), s.Align(s.Center)).Children(func() {
						ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Warning), s.NoShrink(true))
						ui.Text(wk.errText).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Warning), s.Grow(1))
					})
				}
			})

			// 卡片 1：.wslconfig 保注释可视化配置编辑器
			ui.Column().Style(s.Width(s.Fill), s.Padding(12, 15), s.Gap(9), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
				ui.DynamicOn(wslKey, func(wk wslGovViewKey) {
					ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
						ui.Icon(uikit.IconSliders).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
						ui.Text(i18n.T("t_sysops_wsl_cfg_title")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
						if wk.lastSnap != "" {
							uikit.RenderPillButton(p, "wslgov-rollback", uikit.IconHistory, i18n.T("t_sysops_wsl_btn_rollback"), false, func() {
								m.RequestRollbackWSLConfig()
							})
						}
						saveLbl := i18n.T("t_sysops_wsl_btn_save")
						if wk.saving {
							saveLbl = i18n.T("t_sysops_wsl_btn_saving")
						}
						uikit.RenderPrimaryAction(p, "wslgov-save", uikit.IconCheck, saveLbl, func() {
							m.RequestSaveWSLConfig()
						})
					})
					cfgPath := firstNonEmpty(m.wsl.Config.ConfigPath, envmgr.DefaultWSLConfigPath())
					ui.Text(i18n.Tf("t_sysops_wsl_cfg_desc", i18n.Args{"path": cfgPath})).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
				})

				// 输入框仅在后端加载/回滚重同步时刷新，点击选项芯片绝不重建
				ui.DynamicOn(func() uint64 {
					m.bodyRev.Track()
					return m.wsl.DraftSyncSeq
				}, func(_ uint64) {
					ui.Row().Style(s.Gap(10), s.Wrap(true), s.Width(s.Fill)).Children(func() {
						m.renderWSLCompactInput(p, "wsl-mem", i18n.T("t_sysops_wsl_cfg_memory"), &m.wsl.MemoryDraft, "8GB")
						m.renderWSLCompactInput(p, "wsl-proc", i18n.T("t_sysops_wsl_cfg_processors"), &m.wsl.ProcDraft, "6")
						m.renderWSLCompactInput(p, "wsl-swap", i18n.T("t_sysops_wsl_cfg_swap"), &m.wsl.SwapDraft, "4GB")
					})
				})

				ui.DynamicOn(wslKey, func(_ wslGovViewKey) {
					m.renderWSLOptionRow(p, "wsl-net", i18n.T("t_sysops_wsl_cfg_networking"), &m.wsl.NetDraft, []wslChoice{
						{"", i18n.T("t_sysops_wsl_opt_default")},
						{"nat", "nat"},
						{"mirrored", "mirrored"},
					})
					m.renderWSLOptionRow(p, "wsl-reclaim", i18n.T("t_sysops_wsl_cfg_reclaim"), &m.wsl.ReclaimDraft, []wslChoice{
						{"", i18n.T("t_sysops_wsl_opt_default")},
						{"gradual", "gradual"},
						{"dropcache", "dropcache"},
						{"disabled", "disabled"},
					})
					m.renderWSLOptionRow(p, "wsl-sparse", i18n.T("t_sysops_wsl_cfg_sparse"), &m.wsl.SparseDraft, []wslChoice{
						{"", i18n.T("t_sysops_wsl_opt_default")},
						{"true", i18n.T("t_sysops_wsl_opt_enabled")},
						{"false", i18n.T("t_sysops_wsl_opt_disabled")},
					})
					m.renderWSLOptionRow(p, "wsl-dns", i18n.T("t_sysops_wsl_cfg_dns"), &m.wsl.DNSDraft, []wslChoice{
						{"", i18n.T("t_sysops_wsl_opt_default")},
						{"true", i18n.T("t_sysops_wsl_opt_enabled")},
						{"false", i18n.T("t_sysops_wsl_opt_disabled")},
					})
				})
			})

			// 卡片 2：发行版实时运行态、VHDX 体积与安全导出 / 迁移引导
			ui.Column().Style(s.Width(s.Fill), s.Padding(12, 15), s.Gap(9), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
				ui.DynamicOn(wslKey, func(wk wslGovViewKey) {
					ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
						ui.Icon(uikit.IconDisk).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Cyan), s.NoShrink(true))
						ui.Text(i18n.T("t_sysops_wsl_distros_title")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
						uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, formatCountBadge(wk.distroCnt))
					})
				})

				ui.DynamicOn(func() uint64 {
					m.bodyRev.Track()
					return m.wsl.TargetPickSeq
				}, func(_ uint64) {
					ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
						ui.Text(i18n.T("t_sysops_wsl_target_dir_label")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.NoShrink(true))
						box := ui.Row().Style(s.Grow(1), s.MinWidth(220), s.Height(30), s.Padding(0, 9), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight)
						box.Children(func() {
							ui.TextInputBase(uikit.BindString(&m.wsl.TargetDir)).
								Placeholder(i18n.T("t_sysops_wsl_target_dir_ph")).Key("wslgov-target-dir").
								Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).
								Label(i18n.T("t_sysops_wsl_target_dir_label"))
						})
						uikit.RenderPillButton(p, "wslgov-pick-dir", uikit.IconFolder, i18n.T("t_sysops_wsl_btn_pick_dir"), false, func() {
							m.PickWSLTargetDir()
						})
					})
				})

				ui.DynamicOn(wslKey, func(_ wslGovViewKey) {
					if len(m.wsl.Distros) == 0 {
						ui.Text(i18n.T("t_sysops_wsl_distros_empty")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
					} else {
						for idx, d := range m.wsl.Distros {
							distro := d
							rk := fmt.Sprintf("wsld-%d-%s", idx, distro.Name)
							isRunning := strings.EqualFold(distro.State, "Running")
							stBg, stFg, stTxt := p.SurfaceSub, p.TextMuted, i18n.T("t_sysops_wsl_badge_stopped")
							if isRunning {
								stBg, stFg, stTxt = p.SuccessSoft, p.Success, i18n.T("t_sysops_wsl_badge_running")
							}
							ui.Row().Key(rk).Style(s.Width(s.Fill), s.Padding(9, 12), s.Gap(10), s.Radius(9), s.Align(s.Center), s.Wrap(true), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
								ui.Column().Style(s.Grow(1), s.MinWidth(220), s.Gap(3)).Children(func() {
									ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
										ui.Text(distro.Name).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
										uikit.RenderBadge(p, stBg, stFg, stTxt)
										uikit.RenderTinyTag(p, p.Card, p.TextSecondary, fmt.Sprintf("WSL%d", distro.Version))
										if distro.IsDefault {
											uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.T("t_sysops_wsl_badge_default"))
										}
										if distro.VHDXExists && distro.VHDXSizeBytes > 0 {
											vhdxCol := p.Accent
											if distro.VHDXSizeBytes >= 20<<30 {
												vhdxCol = p.Warning
											}
											ui.Text(envmgr.FormatByteSize(distro.VHDXSizeBytes)).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(700))), s.FontFeatures("tnum"), s.TextColor(vhdxCol)).Direction(ui.LeftToRight)
										}
									})
									if distro.VHDXPath != "" {
										ui.Text(distro.VHDXPath).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
									}
								})

								ui.Row().Style(s.Gap(6), s.NoShrink(true), s.Align(s.Center), s.Wrap(true)).Children(func() {
									if distro.BasePath != "" {
										uikit.RenderPillButton(p, rk+"-open", uikit.IconFolder, i18n.T("t_env_btn_open_folder"), false, func() {
											m.openLocalPathInExplorer(distro.BasePath)
										})
									}
									uikit.RenderPillButton(p, rk+"-exp", uikit.IconDownload, i18n.T("t_sysops_wsl_btn_export"), false, func() {
										m.RequestWSLExportDistro(distro.Name)
									})
									uikit.RenderPrimaryAction(p, rk+"-mig", uikit.IconExternalLink, i18n.T("t_sysops_wsl_btn_migrate"), func() {
										m.RequestWSLMigrateDistro(distro.Name)
									})
								})
							})
						}
					}
				})
			})
		})
	})
}

func (m *Module) renderWSLCompactInput(p uikit.Palette, key, label string, draft *string, ph string) {
	ui.Column().Key(key).Style(s.Grow(1), s.MinWidth(160), s.Gap(4)).Children(func() {

		ui.Text(label).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))

		box := ui.Row().Style(s.Width(s.Fill), s.Height(30), s.Padding(0, 9), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight)
		box.Children(func() {
			ui.TextInputBase(uikit.BindString(draft)).
				Placeholder(ph).Key(key+"-in").
				Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).
				Label(label)
		})
	})
}

func (m *Module) renderWSLOptionRow(p uikit.Palette, key, label string, current *string, choices []wslChoice) {
	ui.Row().Key(key).Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {

		ui.Text(label).Style(s.Width(176), s.NoShrink(true), s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
		for _, ch := range choices {
			val := ch.val
			active := strings.EqualFold(strings.TrimSpace(*current), val)
			uikit.RenderToggleChip(p, key+"-"+firstNonEmpty(val, "def"), ch.label, active, func() {
				*current = val
				m.bodyRev.Bump()
			})
		}
	})
}
