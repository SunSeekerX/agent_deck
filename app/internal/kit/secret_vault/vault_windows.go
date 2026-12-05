//go:build windows

package secretvault

import (
	"encoding/base64"
	"strings"
	"unsafe"

	"agent_deck/internal/kit/i18n"
	"golang.org/x/sys/windows"
)

const dpapiPrefix = "dpapi:v1:"

const defaultDomain = "agent_deck.vault.v1"

// Protect 使用 Windows DPAPI (CurrentUser) 加密敏感凭据，输出带版本前缀的密文字符串
func Protect(plain string) (string, error) {
	return ProtectWithDomain(plain, defaultDomain)
}

// Unprotect 使用 Windows DPAPI 解密默认域敏感凭据
func Unprotect(stored string) (string, error) {
	return UnprotectWithDomain(stored, defaultDomain)
}

// ProtectWithDomain 使用指定隔离域熵值通过 Windows DPAPI 加密敏感凭据
func ProtectWithDomain(plain, domain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	if strings.HasPrefix(plain, dpapiPrefix) {
		return plain, nil
	}
	if strings.TrimSpace(domain) == "" {
		domain = defaultDomain
	}
	inBlob := bytesToDataBlob([]byte(plain))
	entropy := bytesToDataBlob([]byte(domain))
	var outBlob windows.DataBlob
	if err := windows.CryptProtectData(
		inBlob,
		nil,
		entropy,
		0,
		nil,
		windows.CRYPTPROTECT_UI_FORBIDDEN,
		&outBlob,
	); err != nil {
		return "", i18n.NewError("t_err_vault_dpapi_encrypt_failed", "Failed to encrypt credentials with DPAPI", nil, err)
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(outBlob.Data)))

	cipherBytes := unsafe.Slice(outBlob.Data, outBlob.Size)
	return dpapiPrefix + base64.StdEncoding.EncodeToString(cipherBytes), nil
}

// UnprotectWithDomain 使用指定隔离域熵值通过 Windows DPAPI 解密敏感凭据
func UnprotectWithDomain(stored, domain string) (string, error) {
	if stored == "" {
		return "", nil
	}
	if !strings.HasPrefix(stored, dpapiPrefix) {
		return "", i18n.NewError("t_err_vault_unknown_format", "Unknown credential ciphertext format; plaintext fallback refused", nil, nil)
	}
	if strings.TrimSpace(domain) == "" {
		domain = defaultDomain
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(stored, dpapiPrefix))
	if err != nil {
		return "", i18n.NewError("t_err_vault_decode_failed", "Failed to decode credential ciphertext", nil, err)
	}
	if len(raw) == 0 {
		return "", nil
	}
	inBlob := bytesToDataBlob(raw)
	entropy := bytesToDataBlob([]byte(domain))
	var outBlob windows.DataBlob
	if err := windows.CryptUnprotectData(
		inBlob,
		nil,
		entropy,
		0,
		nil,
		windows.CRYPTPROTECT_UI_FORBIDDEN,
		&outBlob,
	); err != nil {
		return "", i18n.NewError("t_err_vault_dpapi_decrypt_failed", "Failed to decrypt credentials with DPAPI", nil, err)
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(outBlob.Data)))

	plainBytes := unsafe.Slice(outBlob.Data, outBlob.Size)
	return string(plainBytes), nil
}

// IsProtected 判断字符串是否已是本库加密后的密文格式
func IsProtected(v string) bool {
	return strings.HasPrefix(v, dpapiPrefix)
}

func bytesToDataBlob(data []byte) *windows.DataBlob {
	if len(data) == 0 {
		return &windows.DataBlob{}
	}
	return &windows.DataBlob{
		Size: uint32(len(data)),
		Data: &data[0],
	}
}
