//go:build !windows

package relaydir

// RegisterAgentDeckProtocol 非 Windows 平台占位返回 nil
func RegisterAgentDeckProtocol(string) error {
	return nil
}

// IsAgentDeckProtocolRegistered 非 Windows 平台返回 false
func IsAgentDeckProtocolRegistered() bool {
	return false
}
