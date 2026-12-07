package junkcleaner

import (
	"path/filepath"
	"strings"

	appcfg "agent_deck/internal/core/config"
)

const ConfigSectionName = "junk_cleaner"

// Config 描述垃圾清理模块在 config.toml [modules.junk_cleaner] 中的持久化配置。
type Config struct {
	DeleteMode      string   `json:"deleteMode"` // recycle | permanent
	ArtifactRoots   []string `json:"artifactRoots,omitempty"`
	ArtifactMinDays int      `json:"artifactMinDays"`
	Winapp2Path     string   `json:"winapp2Path,omitempty"`
	ExcludePaths    []string `json:"excludePaths,omitempty"`
	TotalFreedBytes int64    `json:"totalFreedBytes"`
}

// DefaultConfig 返回垃圾清理默认安全配置（普通文件默认移入回收站，冷项目默认 30 天）。
func DefaultConfig() Config {
	return Config{
		DeleteMode:      "recycle",
		ArtifactMinDays: 30,
	}
}

func init() {
	appcfg.RegisterSection(ConfigSectionName, func() any {
		return DefaultConfig()
	})
}

// LoadConfig 从全局配置解码垃圾清理配置节。
func LoadConfig(cfg *appcfg.Config) Config {
	out, err := appcfg.DecodeSection[Config](cfg, ConfigSectionName)
	if err != nil {
		return DefaultConfig()
	}
	if out.DeleteMode != "recycle" && out.DeleteMode != "permanent" {
		out.DeleteMode = "recycle"
	}
	if out.ArtifactMinDays < 0 {
		out.ArtifactMinDays = 30
	}
	return out
}

// SaveConfig 将垃圾清理配置节写回全局配置对象。
func SaveConfig(cfg *appcfg.Config, sec Config) error {
	return appcfg.EncodeSection(cfg, ConfigSectionName, sec)
}

// EffectiveQuarantineDir 返回孤立 MSI 隔离区根目录（严格收敛于 <DataRoot>/quarantine/msi）。
func EffectiveQuarantineDir(dataRoot string) string {
	if strings.TrimSpace(dataRoot) != "" {
		return filepath.Join(dataRoot, "quarantine", "msi")
	}
	return filepath.Join(appcfg.TempDir(), "quarantine", "msi")
}
