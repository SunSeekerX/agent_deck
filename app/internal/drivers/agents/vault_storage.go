package registry

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"agent_deck/internal/core/storage"
	"agent_deck/internal/kit/i18n"
)

// AttachCoreDBVault 将统一存储中枢的 Turso DPAPI 加密表挂载为指定数据目录的 OAuth 账号保险库后端。
// 若存储中枢初始化失败（openErr != nil），注册 fail-closed 阻断后端，防止数据静默分裂到散落文件。
func AttachCoreDBVault(dataRoot string, core *storage.CoreDB, openErr error) {
	root := strings.TrimSpace(dataRoot)
	if root == "" {
		return
	}
	if openErr != nil {
		RegisterAccountVaultBackend(root, &unavailableVaultBackend{err: openErr})
		return
	}
	if core == nil {
		RegisterAccountVaultBackend(root, nil)
		return
	}
	RegisterAccountVaultBackend(root, &coreDBVaultAdapter{core: core})
}

type coreDBVaultAdapter struct {
	core *storage.CoreDB
}

func (ad *coreDBVaultAdapter) ListSavedAccounts() ([]SavedOAuthAccount, error) {
	if ad == nil || ad.core == nil {
		return nil, nil
	}
	rows, err := ad.core.ListOAuthAccounts()
	if err != nil {
		return nil, err
	}
	out := make([]SavedOAuthAccount, 0, len(rows))
	for _, r := range rows {
		acc := SavedOAuthAccount{
			ID:          r.ID,
			AgentID:     r.AgentID,
			AgentName:   r.AgentName,
			EnvID:       r.EnvID,
			EnvLabel:    r.EnvLabel,
			Provider:    r.Provider,
			Account:     r.Account,
			DisplayName: r.DisplayName,
			Plan:        r.Plan,
			AuthMethod:  r.AuthMethod,
			Note:        r.Note,
			ExpiresAt:   r.ExpiresAt,
			Fingerprint: r.Fingerprint,
			SavedAt:     r.SavedAt,
			LastUsedAt:  r.LastUsedAt,
		}
		if strings.TrimSpace(r.FilesJSON) != "" {
			_ = json.Unmarshal([]byte(r.FilesJSON), &acc.Files)
		}
		out = append(out, acc)
	}
	return out, nil
}

func (ad *coreDBVaultAdapter) SaveSavedAccount(acc SavedOAuthAccount) error {
	if ad == nil || ad.core == nil {
		return fmt.Errorf("%s", i18n.T("t_settings_storage_core_uninit"))
	}
	filesRaw, err := json.Marshal(acc.Files)
	if err != nil {
		return err
	}
	return ad.core.UpsertOAuthAccount(storage.OAuthAccountRow{
		ID:          acc.ID,
		AgentID:     acc.AgentID,
		AgentName:   acc.AgentName,
		EnvID:       acc.EnvID,
		EnvLabel:    acc.EnvLabel,
		Provider:    acc.Provider,
		Account:     acc.Account,
		DisplayName: acc.DisplayName,
		Plan:        acc.Plan,
		AuthMethod:  acc.AuthMethod,
		Note:        acc.Note,
		ExpiresAt:   acc.ExpiresAt,
		Fingerprint: acc.Fingerprint,
		SavedAt:     acc.SavedAt,
		LastUsedAt:  acc.LastUsedAt,
		FilesJSON:   string(filesRaw),
	})
}

func (ad *coreDBVaultAdapter) UpdateSavedAccountNote(id, note string) error {
	if ad == nil || ad.core == nil {
		return fmt.Errorf("%s", i18n.T("t_settings_storage_core_uninit"))
	}
	return ad.core.UpdateOAuthAccountNote(id, note)
}

func (ad *coreDBVaultAdapter) TouchSavedAccountUsed(id string, at time.Time) error {
	if ad == nil || ad.core == nil {
		return nil
	}
	return ad.core.TouchOAuthAccountUsed(id, at)
}

func (ad *coreDBVaultAdapter) DeleteSavedAccount(id string) error {
	if ad == nil || ad.core == nil {
		return nil
	}
	return ad.core.DeleteOAuthAccount(id)
}

type unavailableVaultBackend struct {
	err error
}

func (b *unavailableVaultBackend) ListSavedAccounts() ([]SavedOAuthAccount, error) {
	return nil, fmt.Errorf("storage hub unavailable: %w", b.err)
}
func (b *unavailableVaultBackend) SaveSavedAccount(SavedOAuthAccount) error {
	return fmt.Errorf("storage hub unavailable (account save blocked): %w", b.err)
}
func (b *unavailableVaultBackend) UpdateSavedAccountNote(string, string) error {
	return fmt.Errorf("storage hub unavailable: %w", b.err)
}
func (b *unavailableVaultBackend) TouchSavedAccountUsed(string, time.Time) error {
	return fmt.Errorf("storage hub unavailable: %w", b.err)
}
func (b *unavailableVaultBackend) DeleteSavedAccount(string) error {
	return fmt.Errorf("storage hub unavailable: %w", b.err)
}
