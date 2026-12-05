package appcfg

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoggingConfigDefaultsNormalizationAndLegacyUpgrade(t *testing.T) {
	// 1. 全新默认配置具备最佳实践参数
	cfg := DefaultConfig()
	if cfg.Logging.Level != "info" || cfg.Logging.MaxSizeMB != 10 || cfg.Logging.MaxFiles != 10 ||
		cfg.Logging.MaxAgeDays != 14 || !cfg.Logging.Compress || cfg.Logging.KeepCrashReports != 30 {
		t.Fatalf("unexpected default logging config: %+v", cfg.Logging)
	}

	// 2. 老版本 config.toml（不含 [logging] 节）加载后必须无缝继承 Compress=true 默认值
	tmp := t.TempDir()
	legacyPath := filepath.Join(tmp, "config.toml")
	if err := os.WriteFile(legacyPath, []byte("theme = \"dark\"\n"), 0o600); err != nil {
		t.Fatalf("write legacy config: %v", err)
	}
	res, err := Load(legacyPath)
	if err != nil {
		t.Fatalf("Load legacy config: %v", err)
	}
	res.Config.Normalize()
	if !res.Config.Logging.Compress || res.Config.Logging.Level != "info" || res.Config.Logging.MaxSizeMB != 10 {
		t.Fatalf("legacy upgrade did not inherit logging defaults: %+v", res.Config.Logging)
	}

	// 3. 显式关闭 Compress=false 并保存后再次读取不得被覆盖回 true
	res.Config.Logging.Compress = false
	res.Config.Logging.Level = "debug"
	res.Config.Logging.MaxSizeMB = 20
	if err := SaveAtomic(legacyPath, res.Config); err != nil {
		t.Fatalf("SaveAtomic: %v", err)
	}
	reloaded, err := Load(legacyPath)
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	reloaded.Config.Normalize()
	if reloaded.Config.Logging.Compress {
		t.Fatalf("explicit Compress=false was overwritten back to true")
	}
	if reloaded.Config.Logging.Level != "debug" || reloaded.Config.Logging.MaxSizeMB != 20 {
		t.Fatalf("unexpected reloaded logging config: %+v", reloaded.Config.Logging)
	}
}

func TestLoggingEffectiveDefaultsAndExplicitChoices(t *testing.T) {
	root := t.TempDir()
	cases := []struct{ name, content, want string }{
		{"missing", "", "debug"},
		{"legacy", "theme = \"dark\"\n", "debug"},
		{"explicit_info", "[logging]\nlevel = \"info\"\n", "info"},
		{"explicit_warn", "[logging]\nlevel = \"warn\"\n", "warn"},
		{"edited_automatic", "[logging]\nconfigured = false\nlevel = \"warn\"\n", "warn"},
		{"explicit_automatic_info", "[logging]\nconfigured = false\nlevel = \"info\"\n", "info"},
		{"automatic", "[logging]\nconfigured = false\n", "debug"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(root, tc.name+".toml")
			if tc.content != "" {
				if err := os.WriteFile(path, []byte(tc.content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			result, err := Load(path)
			if err != nil {
				t.Fatal(err)
			}
			if got := result.Config.Logging.EffectiveLevel(true, ""); got != tc.want {
				t.Fatalf("got %s want %s", got, tc.want)
			}
			if got := result.Config.Logging.EffectiveLevel(true, "error"); got != "error" {
				t.Fatalf("override lost: %s", got)
			}
			if tc.want == "debug" && result.Config.Logging.EffectiveLevel(false, "") != "info" {
				t.Fatal("release must default to info")
			}
			if err := SaveAtomic(path, result.Config); err != nil {
				t.Fatal(err)
			}
			again, err := Load(path)
			if err != nil {
				t.Fatal(err)
			}
			if got := again.Config.Logging.EffectiveLevel(true, ""); got != tc.want {
				t.Fatalf("save changed default: %s", got)
			}
		})
	}
}
