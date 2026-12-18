//go:build !windows

package registry

// CheckAgentUpdatePreflight 在非 Windows 平台无需执行 Windows 可执行文件占用检查。
func CheckAgentUpdatePreflight(DiscoveredAgent, UpdateOption) (AgentUpdatePreflight, error) {
	return AgentUpdatePreflight{}, nil
}
