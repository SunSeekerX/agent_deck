package main

import (
	"agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/drivers/agents"
	accountsui "agent_deck/internal/modules/accounts/ui"
	agentsui "agent_deck/internal/modules/agents/ui"
	assistantui "agent_deck/internal/modules/assistant/ui"
	chatui "agent_deck/internal/modules/chat/ui"
	cmdguideui "agent_deck/internal/modules/cmd_guide/ui"
	codewsui "agent_deck/internal/modules/code_workspace/ui"
	compareui "agent_deck/internal/modules/compare/ui"
	costledgerui "agent_deck/internal/modules/cost_ledger/ui"
	disklensui "agent_deck/internal/modules/disk_lens/ui"
	drivermgrui "agent_deck/internal/modules/driver_manager/ui"
	envmgrui "agent_deck/internal/modules/env_manager/ui"
	gatewayui "agent_deck/internal/modules/gateway/ui"
	hardwareui "agent_deck/internal/modules/hardware_info/ui"
	junkcleanerui "agent_deck/internal/modules/junk_cleaner/ui"
	mcpserverui "agent_deck/internal/modules/mcp_server/ui"
	mcpsyncui "agent_deck/internal/modules/mcp_sync/ui"
	networkui "agent_deck/internal/modules/network/ui"
	quickstartui "agent_deck/internal/modules/quickstart/ui"
	reviewloopui "agent_deck/internal/modules/review_loop/ui"
	sessionsui "agent_deck/internal/modules/sessions/ui"
	settingsui "agent_deck/internal/modules/settings/ui"
	sftpui "agent_deck/internal/modules/sftp/ui"
	softwareui "agent_deck/internal/modules/software_manager/ui"
	sshui "agent_deck/internal/modules/ssh/ui"
	terminalui "agent_deck/internal/modules/terminal/ui"
	wintweakui "agent_deck/internal/modules/win_tweak/ui"
	"agent_deck/internal/shell"
)

// defaultFeatures 是全应用唯一的积木模块装配清单。
// 黄金可删性检验：删掉任意 1 个 modules/<domain>/ 目录 + 删掉此处对应 1 行，全仓仍编译全绿。
func defaultFeatures() []host.Feature {
	agMod := agentsui.New()
	mcpFeat, rulesFeat := mcpsyncui.NewFeaturePair()
	settingsFeat, historyFeat, heatmapFeat := settingsui.NewFeatureSet()

	return []host.Feature{
		// 核心智能体分组 (GroupAgents)
		quickstartui.New(),
		agMod,
		accountsui.New(),
		sessionsui.New(),
		mcpFeat,
		rulesFeat,
		gatewayui.New(),
		costledgerui.New(),
		historyFeat,
		agentsui.NewSupportedFeature(agMod),
		cmdguideui.New(),

		// 环境与诊断分组 (GroupTools)
		envmgrui.New(),
		networkui.New(),
		wintweakui.New(),
		disklensui.New(),
		softwareui.New(),
		drivermgrui.New(),
		hardwareui.New(),
		junkcleanerui.New(),
		heatmapFeat,
		settingsFeat,

		// 连接与工作台分组 (GroupConnect)
		terminalui.New(),
		sshui.New(),
		sftpui.New(),
		compareui.New(),
		reviewloopui.New(),
		assistantui.New(),
		chatui.New(),
		codewsui.New(),
		mcpserverui.New(),
	}
}

// attachStorageHooks 将驱动层存储后端挂接到微内核壳层，使 internal/shell 保持零 drivers 依赖。
func attachStorageHooks(opts *shell.Options) {
	if opts == nil {
		return
	}
	opts.OnHubOpened = func(layout appcfg.DataLayout, hub *storage.Hub) {
		if hub != nil {
			registry.AttachCoreDBVault(layout.Root, hub.Core, nil)
		}
	}
	opts.OnHubClosing = func(layout appcfg.DataLayout) {
		registry.RegisterAccountVaultBackend(layout.Root, nil)
	}
}
