package drivermgr

import (
	"path/filepath"
	"strings"

	appcfg "agent_deck/internal/core/config"
)

const ConfigSectionName = "driver_manager"

// Config 描述驱动管理模块在 config.toml [modules.driver_manager] 中的持久化设置。
type Config struct {
	ProtectedKeys      []string `json:"protectedKeys,omitempty"`
	BackupRoot         string   `json:"backupRoot,omitempty"`
	BackupBeforeDelete bool     `json:"backupBeforeDelete"`
	EnableCatalogCheck bool     `json:"enableCatalogCheck"`
	CreateRestorePoint bool     `json:"createRestorePoint"`
	ShowVirtualDevices bool     `json:"showVirtualDevices,omitempty"`
}

// DefaultConfig 返回驱动管理模块默认安全配置（默认开启删前 SHA-256 备份与官方 Catalog 辅助查询）。
func DefaultConfig() Config {
	return Config{
		BackupBeforeDelete: true,
		EnableCatalogCheck: true,
		CreateRestorePoint: false,
		ShowVirtualDevices: false,
	}
}

func init() {
	appcfg.RegisterSection(ConfigSectionName, func() any {
		return DefaultConfig()
	})
}

// LoadConfig 从全局配置解码驱动管理配置节。
func LoadConfig(cfg *appcfg.Config) Config {
	out, err := appcfg.DecodeSection[Config](cfg, ConfigSectionName)
	if err != nil {
		return DefaultConfig()
	}
	return out
}

// SaveConfig 将驱动管理配置节写回全局配置对象。
func SaveConfig(cfg *appcfg.Config, sec Config) error {
	return appcfg.EncodeSection(cfg, ConfigSectionName, sec)
}

// EffectiveBackupRoot 解析生效的驱动备份根目录（便携/开发隔离态默认落 <DataRoot>/driver_backups）。
func EffectiveBackupRoot(sec Config, dataRoot string) string {
	if p := strings.TrimSpace(sec.BackupRoot); p != "" {
		return filepath.Clean(p)
	}
	if strings.TrimSpace(dataRoot) != "" {
		return filepath.Join(dataRoot, "driver_backups")
	}
	return filepath.Join(appcfg.TempDir(), "driver_backups")
}

// ProtectedKeySet 将三元组保护列表转为 O(1) 查找集合。
func (c Config) ProtectedKeySet() map[string]bool {
	out := make(map[string]bool, len(c.ProtectedKeys))
	for _, k := range c.ProtectedKeys {
		norm := strings.ToLower(strings.TrimSpace(k))
		if norm != "" {
			out[norm] = true
		}
	}
	return out
}
