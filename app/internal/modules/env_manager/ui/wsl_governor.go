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
	"github.com/egoist/mygo/ui"
)

// wslGovernorState 承载 WSL2 全生命周期治理中心子页签状态
type wslGovernorState struct {
	Loaded        bool
	Loading       bool
	Saving        bool
	Config        envmgr.WSLConfig
	MemoryDraft   string
	ProcDraft     string
	SwapDraft     string
	NetDraft      string
	ReclaimDraft  string
	SparseDraft   string
	DNSDraft      string
	LastSnapPath  string
	Distros       []envmgr.WSLDistroRuntime
	TargetDir     string
	Err           string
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

func (m *Module) renderEnvWSL2GovernorSubTab(c *ui.Context, p uikit.Palette, _ envscan.Environment) {
	m.ensureWSL2GovernorLoaded()

	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Selectable().Gap(11).Padding(0, 2, 16, 0).Children(func() {
			// 顶部态势与安全关机条
			ui.Row(c).FillWidth().Padding(11, 15).Gap(12).Radius(11).AlignItems(ui.Center).Wrap().
				Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
				ui.Icon(c, uikit.IconTerminal).Size(18, 18).TextColor(p.Accent).Shrink(0)
				ui.Column(c).Grow(1).MinWidth(220).Gap(2).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
						ui.Text(c, i18n.T("t_sysops_wsl_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text)
						if m.wsl.Loading {
							uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_env_badge_scanning_short"))
						}
					})
					ui.Text(c, i18n.T("t_sysops_wsl_desc")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
				})
				ui.Row(c).Gap(6).Shrink(0).AlignItems(ui.Center).Wrap().Children(func() {
					if uikit.RenderPillButton(c, p, "wslgov-refresh", uikit.IconRefresh, i18n.T("t_sysops_wsl_btn_refresh"), m.wsl.Loading) {
						m.RefreshWSL2GovernorAsync(true)
					}
					if uikit.RenderDangerAction(c, p, "wslgov-shutdown", uikit.IconStop, i18n.T("t_sysops_wsl_btn_shutdown")) {
						m.RequestWSLShutdown()
					}
				})
			})

			if m.wsl.Err != "" {
				ui.Row(c).FillWidth().Padding(8, 12).Gap(8).Radius(8).
					Background(p.WarningSoft).Border(1, p.Warning.Alpha(0.35)).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, uikit.IconAlert).Size(14, 14).TextColor(p.Warning).Shrink(0)
					ui.Text(c, m.wsl.Err).FontSize(p.FS(11.5)).TextColor(p.Warning).Grow(1)
				})
			}

			// 卡片 1：.wslconfig 保注释可视化配置编辑器
			ui.Column(c).FillWidth().Padding(12, 15).Gap(9).Radius(11).
				Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
					ui.Icon(c, uikit.IconSliders).Size(15, 15).TextColor(p.Accent).Shrink(0)
					ui.Text(c, i18n.T("t_sysops_wsl_cfg_title")).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
					if m.wsl.LastSnapPath != "" {
						if uikit.RenderPillButton(c, p, "wslgov-rollback", uikit.IconHistory, i18n.T("t_sysops_wsl_btn_rollback"), false) {
							m.RequestRollbackWSLConfig()
						}
					}
					saveLbl := i18n.T("t_sysops_wsl_btn_save")
					if m.wsl.Saving {
						saveLbl = i18n.T("t_sysops_wsl_btn_saving")
					}
					if uikit.RenderPrimaryAction(c, p, "wslgov-save", uikit.IconCheck, saveLbl) {
						m.RequestSaveWSLConfig()
					}
				})

				cfgPath := firstNonEmpty(m.wsl.Config.ConfigPath, envmgr.DefaultWSLConfigPath())
				ui.Text(c, i18n.Tf("t_sysops_wsl_cfg_desc", i18n.Args{"path": cfgPath})).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)

				ui.Row(c).Gap(10).Wrap().FillWidth().Children(func() {
					m.renderWSLCompactInput(c, p, "wsl-mem", i18n.T("t_sysops_wsl_cfg_memory"), &m.wsl.MemoryDraft, "8GB")
					m.renderWSLCompactInput(c, p, "wsl-proc", i18n.T("t_sysops_wsl_cfg_processors"), &m.wsl.ProcDraft, "6")
					m.renderWSLCompactInput(c, p, "wsl-swap", i18n.T("t_sysops_wsl_cfg_swap"), &m.wsl.SwapDraft, "4GB")
				})

				m.renderWSLOptionRow(c, p, "wsl-net", i18n.T("t_sysops_wsl_cfg_networking"), &m.wsl.NetDraft, []wslChoice{
					{"", i18n.T("t_sysops_wsl_opt_default")},
					{"nat", "nat"},
					{"mirrored", "mirrored"},
				})
				m.renderWSLOptionRow(c, p, "wsl-reclaim", i18n.T("t_sysops_wsl_cfg_reclaim"), &m.wsl.ReclaimDraft, []wslChoice{
					{"", i18n.T("t_sysops_wsl_opt_default")},
					{"gradual", "gradual"},
					{"dropcache", "dropcache"},
					{"disabled", "disabled"},
				})
				m.renderWSLOptionRow(c, p, "wsl-sparse", i18n.T("t_sysops_wsl_cfg_sparse"), &m.wsl.SparseDraft, []wslChoice{
					{"", i18n.T("t_sysops_wsl_opt_default")},
					{"true", i18n.T("t_sysops_wsl_opt_enabled")},
					{"false", i18n.T("t_sysops_wsl_opt_disabled")},
				})
				m.renderWSLOptionRow(c, p, "wsl-dns", i18n.T("t_sysops_wsl_cfg_dns"), &m.wsl.DNSDraft, []wslChoice{
					{"", i18n.T("t_sysops_wsl_opt_default")},
					{"true", i18n.T("t_sysops_wsl_opt_enabled")},
					{"false", i18n.T("t_sysops_wsl_opt_disabled")},
				})
			})

			// 卡片 2：发行版实时运行态、VHDX 体积与安全导出 / 迁移引导
			ui.Column(c).FillWidth().Padding(12, 15).Gap(9).Radius(11).
				Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
					ui.Icon(c, uikit.IconDisk).Size(15, 15).TextColor(p.Cyan).Shrink(0)
					ui.Text(c, i18n.T("t_sysops_wsl_distros_title")).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
					uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, formatCountBadge(len(m.wsl.Distros)))
				})

				ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
					ui.Text(c, i18n.T("t_sysops_wsl_target_dir_label")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Shrink(0)
					box := ui.Row(c).Grow(1).MinWidth(220).Height(30).Padding(0, 9).Radius(7).
						Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Direction(ui.LeftToRight)
					box.Children(func() {
						ui.TextInputBase(c.Key("wslgov-target-dir"), &m.wsl.TargetDir).
							Grow(1).MinWidth(0).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).
							Placeholder(i18n.T("t_sysops_wsl_target_dir_ph")).Label(i18n.T("t_sysops_wsl_target_dir_label"))
					})
					if uikit.RenderPillButton(c, p, "wslgov-pick-dir", uikit.IconFolder, i18n.T("t_sysops_wsl_btn_pick_dir"), false) {
						m.PickWSLTargetDir()
					}
				})

				if len(m.wsl.Distros) == 0 {
					ui.Text(c, i18n.T("t_sysops_wsl_distros_empty")).FontSize(p.FS(12)).TextColor(p.TextMuted)
				} else {
					for idx, d := range m.wsl.Distros {
						distro := d
						rk := fmt.Sprintf("wsld-%d-%s", idx, distro.Name)
						isRunning := strings.EqualFold(distro.State, "Running")
						stBg, stFg, stTxt := p.SurfaceSub, p.TextMuted, i18n.T("t_sysops_wsl_badge_stopped")
						if isRunning {
							stBg, stFg, stTxt = p.SuccessSoft, p.Success, i18n.T("t_sysops_wsl_badge_running")
						}

						ui.Row(c.Key(rk)).FillWidth().Padding(9, 12).Gap(10).Radius(9).AlignItems(ui.Center).Wrap().
							Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
							ui.Column(c).Grow(1).MinWidth(220).Gap(3).Children(func() {
								ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
									ui.Text(c, distro.Name).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text)
									uikit.RenderBadge(c, p, stBg, stFg, stTxt)
									uikit.RenderTinyTag(c, p, p.Card, p.TextSecondary, fmt.Sprintf("WSL%d", distro.Version))
									if distro.IsDefault {
										uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, i18n.T("t_sysops_wsl_badge_default"))
									}
									if distro.VHDXExists && distro.VHDXSizeBytes > 0 {
										vhdxCol := p.Accent
										if distro.VHDXSizeBytes >= 20<<30 {
											vhdxCol = p.Warning
										}
										ui.Text(c, envmgr.FormatByteSize(distro.VHDXSizeBytes)).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoFW(700)).FontFeatures("tnum").TextColor(vhdxCol).Direction(ui.LeftToRight)
									}
								})
								if distro.VHDXPath != "" {
									ui.Text(c, distro.VHDXPath).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
								}
							})

							ui.Row(c).Gap(6).Shrink(0).AlignItems(ui.Center).Wrap().Children(func() {
								if distro.BasePath != "" {
									if uikit.RenderPillButton(c, p, rk+"-open", uikit.IconFolder, i18n.T("t_env_btn_open_folder"), false) {
										m.openLocalPathInExplorer(distro.BasePath)
									}
								}
								if uikit.RenderPillButton(c, p, rk+"-exp", uikit.IconDownload, i18n.T("t_sysops_wsl_btn_export"), false) {
									m.RequestWSLExportDistro(distro.Name)
								}
								if uikit.RenderPrimaryAction(c, p, rk+"-mig", uikit.IconExternalLink, i18n.T("t_sysops_wsl_btn_migrate")) {
									m.RequestWSLMigrateDistro(distro.Name)
								}
							})
						})
					}
				}
			})
		})
	})
}

func (m *Module) renderWSLCompactInput(c *ui.Context, p uikit.Palette, key, label string, draft *string, ph string) {
	ui.Column(c.Key(key)).Grow(1).MinWidth(160).Gap(4).Children(func() {
		ui.Text(c, label).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
		box := ui.Row(c).FillWidth().Height(30).Padding(0, 9).Radius(7).
			Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Direction(ui.LeftToRight)
		box.Children(func() {
			ui.TextInputBase(c.Key(key+"-in"), draft).
				Grow(1).MinWidth(0).FontSize(p.FS(12)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).
				Placeholder(ph).Label(label)
		})
	})
}

func (m *Module) renderWSLOptionRow(c *ui.Context, p uikit.Palette, key, label string, current *string, choices []wslChoice) {
	ui.Row(c.Key(key)).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
		ui.Text(c, label).Width(176).Shrink(0).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
		for _, ch := range choices {
			active := strings.EqualFold(strings.TrimSpace(*current), ch.val)
			if uikit.RenderToggleChip(c, p, key+"-"+firstNonEmpty(ch.val, "def"), ch.label, active) {
				*current = ch.val
			}
		}
	})
}
