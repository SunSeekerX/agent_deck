package registry

import (
	"agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/model"
)

// AgentRuntimePort 定义 L2 层的 Agent 运行时只读与操作端口，供 L3 各垂直业务积木通过 host.UseService 安全协作，无需互相 import。
type AgentRuntimePort interface {
	Agents() []DiscoveredAgent
	AgentVersions() map[string]AgentVersionInfo
	ConfigProfiles() []ConfigProfile
	SavedAccounts() []SavedOAuthAccount
	MCPServers() []appcfg.MCPServerConfig
	RuleFiles() []model.RuleFile
	Skills() []model.SkillEntry
	RefreshAgents()
	RefreshProfiles()
	RefreshAccounts()
	OpenCustomConfigModal(editIndex int)
}

// RemoteDiscoverySnapshot 汇总通过 SSH/SFTP 同步得到的远端环境、Agent、会话、Rules 与 MCP 快照。
type RemoteDiscoverySnapshot struct {
	Envs       []envscan.Environment
	Agents     []DiscoveredAgent
	Sessions   []model.SessionMeta
	Rules      []model.RuleFile
	MCPServers []appcfg.MCPServerConfig
}

// RemoteDiscoveryProvider 由 SSH 模块注册到 HostContext.Services()，供全局 Agent/Sessions/Rules 页面按需合并远端数据。
type RemoteDiscoveryProvider interface {
	RemoteSnapshot() RemoteDiscoverySnapshot
}

// ClientReloadPort 定义 L2 层“配置/账号切换后检测运行中客户端并弹窗引导重启”的窄服务端口，
// 由 modules/agents/ui 注册到 HostContext.Services()，供 agents / quickstart / accounts / mcp_sync 等积木解耦触发。
type ClientReloadPort interface {
	PromptClientReload(plan ClientReloadPlan)
}
