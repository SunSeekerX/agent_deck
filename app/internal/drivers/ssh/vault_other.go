//go:build !windows

package sshcore

import "agent_deck/internal/kit/secret_vault"

const sshVaultDomain = "agent_deck.sshcore.local.v1"

// ProtectSecret 在非 Windows 环境复用统一 secretvault (AES-256-GCM) 加密 SSH 凭据
func ProtectSecret(plain string) (string, error) {
	return secretvault.ProtectWithDomain(plain, sshVaultDomain)
}

// UnprotectSecret 在非 Windows 环境解密 SSH 凭据
func UnprotectSecret(stored string) (string, error) {
	return secretvault.UnprotectWithDomain(stored, sshVaultDomain)
}
