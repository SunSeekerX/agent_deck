package registry

// AgentUpdatePreflight 汇总执行官方更新命令前的文件占用检查结果。
type AgentUpdatePreflight struct {
	RunningProcessCount int
}
