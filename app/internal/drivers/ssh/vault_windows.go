//go:build windows

package sshcore

import "agent_deck/internal/kit/secret_vault"

const sshVaultDomain = "agent_deck.sshcore.vault.v1"

// ProtectSecret 使用统一 secretvault 的 Windows DPAPI (CurrentUser) 加密 SSH 凭据
func ProtectSecret(plain string) (string, error) {
	return secretvault.ProtectWithDomain(plain, sshVaultDomain)
}

// UnprotectSecret 使用统一 secretvault 的 Windows DPAPI 解密 SSH 凭据
func UnprotectSecret(stored string) (string, error) {
	return secretvault.UnprotectWithDomain(stored, sshVaultDomain)
}
