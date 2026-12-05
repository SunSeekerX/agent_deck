//go:build windows

package relaydir

import (
	"fmt"
	"os"
	"strings"

	winreg "golang.org/x/sys/windows/registry"
)

// RegisterAgentDeckProtocol 在当前用户注册表 HKCU\Software\Classes\agentdeck 注册自有协议处理器（免 UAC，绝不抢占 ccswitch://）
func RegisterAgentDeckProtocol(exePath string) error {
	exe := strings.TrimSpace(exePath)
	if exe == "" {
		p, err := os.Executable()
		if err != nil {
			return err
		}
		exe = p
	}
	baseKey, _, err := winreg.CreateKey(winreg.CURRENT_USER, `Software\Classes\`+ProtocolScheme, winreg.SET_VALUE)
	if err != nil {
		return err
	}
	defer baseKey.Close()
	if err := baseKey.SetStringValue("", "URL:AgentDeck Protocol"); err != nil {
		return err
	}
	if err := baseKey.SetStringValue("URL Protocol", ""); err != nil {
		return err
	}

	cmdKey, _, err := winreg.CreateKey(winreg.CURRENT_USER, `Software\Classes\`+ProtocolScheme+`\shell\open\command`, winreg.SET_VALUE)
	if err != nil {
		return err
	}
	defer cmdKey.Close()
	cmd := fmt.Sprintf(`"%s" "%%1"`, exe)
	return cmdKey.SetStringValue("", cmd)
}

// IsAgentDeckProtocolRegistered 检查 HKCU 下是否已注册 agentdeck:// 协议
func IsAgentDeckProtocolRegistered() bool {
	k, err := winreg.OpenKey(winreg.CURRENT_USER, `Software\Classes\`+ProtocolScheme+`\shell\open\command`, winreg.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetStringValue("")
	return err == nil && strings.TrimSpace(v) != ""
}
