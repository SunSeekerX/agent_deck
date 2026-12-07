package registry

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"agent_deck/internal/core/storage"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/secret_vault"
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

// ListSavedAccountMetas 直接查询 oauth_accounts 元数据列（跳过 files_enc），零 DPAPI 解密 RPC。
func (ad *coreDBVaultAdapter) ListSavedAccountMetas() ([]SavedOAuthAccount, error) {
	if ad == nil || ad.core == nil || ad.core.DB() == nil {
		return nil, nil
	}
	rows, err := ad.core.DB().Query(`
		SELECT
			id, agent_id, agent_name, env_id, env_label, provider, account,
			display_name, plan, auth_method, note, expires_at_ms, fingerprint,
			saved_at_ms, last_used_at_ms
		FROM oauth_accounts
		ORDER BY agent_id ASC, last_used_at_ms DESC, saved_at_ms DESC, account ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []SavedOAuthAccount
	for rows.Next() {
		var (
			acc                    SavedOAuthAccount
			expMs, savedMs, usedMs int64
		)
		if err := rows.Scan(
			&acc.ID, &acc.AgentID, &acc.AgentName, &acc.EnvID, &acc.EnvLabel, &acc.Provider, &acc.Account,
			&acc.DisplayName, &acc.Plan, &acc.AuthMethod, &acc.Note, &expMs, &acc.Fingerprint,
			&savedMs, &usedMs,
		); err != nil {
			return nil, err
		}
		if expMs > 0 {
			acc.ExpiresAt = time.UnixMilli(expMs).UTC()
		}
		if savedMs > 0 {
			acc.SavedAt = time.UnixMilli(savedMs).UTC()
		}
		if usedMs > 0 {
			acc.LastUsedAt = time.UnixMilli(usedMs).UTC()
		}
		out = append(out, acc)
	}
	return out, rows.Err()
}

// GetSavedAccount 按 ID 仅解密单条账号的 files_enc，避免全表 DPAPI 解密。
func (ad *coreDBVaultAdapter) GetSavedAccount(id string) (SavedOAuthAccount, bool, error) {
	if ad == nil || ad.core == nil || ad.core.DB() == nil {
		return SavedOAuthAccount{}, false, nil
	}
	var (
		acc                    SavedOAuthAccount
		expMs, savedMs, usedMs int64
		filesEnc               string
	)
	err := ad.core.DB().QueryRow(`
		SELECT
			id, agent_id, agent_name, env_id, env_label, provider, account,
			display_name, plan, auth_method, note, expires_at_ms, fingerprint,
			saved_at_ms, last_used_at_ms, files_enc
		FROM oauth_accounts
		WHERE id = ?
	`, id).Scan(
		&acc.ID, &acc.AgentID, &acc.AgentName, &acc.EnvID, &acc.EnvLabel, &acc.Provider, &acc.Account,
		&acc.DisplayName, &acc.Plan, &acc.AuthMethod, &acc.Note, &expMs, &acc.Fingerprint,
		&savedMs, &usedMs, &filesEnc,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return SavedOAuthAccount{}, false, nil
	}
	if err != nil {
		return SavedOAuthAccount{}, false, err
	}
	if expMs > 0 {
		acc.ExpiresAt = time.UnixMilli(expMs).UTC()
	}
	if savedMs > 0 {
		acc.SavedAt = time.UnixMilli(savedMs).UTC()
	}
	if usedMs > 0 {
		acc.LastUsedAt = time.UnixMilli(usedMs).UTC()
	}
	if filesEnc != "" {
		if plain, derr := secretvault.UnprotectWithDomain(filesEnc, oauthVaultDomain); derr == nil && strings.TrimSpace(plain) != "" {
			_ = json.Unmarshal([]byte(plain), &acc.Files)
		}
	}
	return acc, true, nil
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
func (b *unavailableVaultBackend) ListSavedAccountMetas() ([]SavedOAuthAccount, error) {
	return nil, fmt.Errorf("storage hub unavailable: %w", b.err)
}
func (b *unavailableVaultBackend) GetSavedAccount(string) (SavedOAuthAccount, bool, error) {
	return SavedOAuthAccount{}, false, fmt.Errorf("storage hub unavailable: %w", b.err)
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
