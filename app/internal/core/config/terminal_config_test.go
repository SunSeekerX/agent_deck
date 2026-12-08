package appcfg

import "testing"

func TestTerminalThemeModeAndServiceDrawerClamping(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.Terminal.NormalizedThemeMode() != "auto" {
		t.Fatalf("default theme mode want auto, got %q", cfg.Terminal.NormalizedThemeMode())
	}
	for _, mode := range []string{"auto", "dark", "light", "dual", "single"} {
		cfg.Terminal.ThemeMode = mode
		if got := cfg.Terminal.NormalizedThemeMode(); got != mode {
			t.Fatalf("NormalizedThemeMode(%q) = %q", mode, got)
		}
	}

	// 验证 ServiceDrawerPercent 在高窗口（如 2000px 下 88px = 4.4%）拖动到很矮时不再弹回，仅在 [1, 99] 安全边界夹紧
	cfg.Terminal.ServiceDrawerPercent = 4.4
	cfg.Normalize()
	if cfg.Terminal.ServiceDrawerPercent != 4.4 {
		t.Fatalf("ServiceDrawerPercent=4.4 should stay 4.4 on tall windows, got %v", cfg.Terminal.ServiceDrawerPercent)
	}
	cfg.Terminal.ServiceDrawerPercent = 0.2
	cfg.Normalize()
	if cfg.Terminal.ServiceDrawerPercent != 1 {
		t.Fatalf("ServiceDrawerPercent=0.2 should clamp to 1, got %v", cfg.Terminal.ServiceDrawerPercent)
	}
	cfg.Terminal.ServiceDrawerPercent = 120
	cfg.Normalize()
	if cfg.Terminal.ServiceDrawerPercent != 99 {
		t.Fatalf("ServiceDrawerPercent=120 should clamp to 99, got %v", cfg.Terminal.ServiceDrawerPercent)
	}
	cfg.Terminal.ServiceDrawerPercent = 0
	cfg.Normalize()
	if cfg.Terminal.ServiceDrawerPercent != 34 {
		t.Fatalf("ServiceDrawerPercent=0 should default to 34, got %v", cfg.Terminal.ServiceDrawerPercent)
	}

	// 验证 ThemeFingerprint 不随字号/光标变化，避免误触发终端全量重绘
	fp1 := cfg.Terminal.ThemeFingerprint(100)
	cfg.Terminal.FontSize = 20
	cfg.Terminal.CursorStyle = "underline"
	fp2 := cfg.Terminal.ThemeFingerprint(100)
	if fp1 != fp2 {
		t.Fatalf("ThemeFingerprint changed on unrelated font/cursor edit: %q vs %q", fp1, fp2)
	}
	cfg.Terminal.ThemeMode = "dark"
	if cfg.Terminal.ThemeFingerprint(100) == fp1 {
		t.Fatalf("ThemeFingerprint must change when ThemeMode changes")
	}
}

func TestTerminalDefaultFontSizeAndCopyOnSelectDefaults(t *testing.T) {
	cfg := DefaultConfig()
	if DefaultFontSize != 14 {
		t.Fatalf("UI DefaultFontSize should stay 14, got %d", DefaultFontSize)
	}
	if DefaultTerminalFontSize != 12 {
		t.Fatalf("DefaultTerminalFontSize want 12, got %d", DefaultTerminalFontSize)
	}
	if cfg.Terminal.FontSize != 12 {
		t.Fatalf("default terminal FontSize want 12, got %v", cfg.Terminal.FontSize)
	}
	if cfg.SSH.FontSize != 12 {
		t.Fatalf("default SSH FontSize want 12, got %v", cfg.SSH.FontSize)
	}
	if cfg.Terminal.CopyOnSelect {
		t.Fatalf("default terminal CopyOnSelect should be false so only Ctrl+C with selection copies")
	}
	if cfg.SSH.CopyOnSelect {
		t.Fatalf("default SSH CopyOnSelect should be false so only Ctrl+C with selection copies")
	}

	cfg.Terminal.FontSize = 0
	cfg.SSH.FontSize = 99
	cfg.Normalize()
	if cfg.Terminal.FontSize != 12 {
		t.Fatalf("normalized invalid terminal FontSize want 12, got %v", cfg.Terminal.FontSize)
	}
	if cfg.SSH.FontSize != 12 {
		t.Fatalf("normalized invalid SSH FontSize want 12, got %v", cfg.SSH.FontSize)
	}

	cfg.Terminal.FontSize = 14.5
	cfg.SSH.FontSize = 15
	cfg.Normalize()
	if cfg.Terminal.FontSize != 14.5 || cfg.SSH.FontSize != 15 {
		t.Fatalf("valid custom terminal/SSH font sizes should be preserved: term=%v ssh=%v", cfg.Terminal.FontSize, cfg.SSH.FontSize)
	}
}

func TestTerminalKeybindingsDefaultUpgradeAndClone(t *testing.T) {
	cfg := DefaultConfig()
	if !cfg.Terminal.KeybindingsInitialized || len(cfg.Terminal.Keybindings) == 0 {
		t.Fatalf("default config should initialize built-in shift+enter newline keybinding")
	}
	if cfg.Terminal.Keybindings[0].Keys != "shift+enter" || cfg.Terminal.Keybindings[0].Action != "insert_newline" || cfg.Terminal.Keybindings[0].Disabled {
		t.Fatalf("unexpected default keybinding: %+v", cfg.Terminal.Keybindings[0])
	}

	// 模拟老版本 config.json 升级：KeybindingsInitialized == false 且切片为空 -> 自动注入默认 Shift+Enter 智能换行
	legacy := Config{}
	legacy.Normalize()
	if !legacy.Terminal.KeybindingsInitialized || len(legacy.Terminal.Keybindings) != 1 || legacy.Terminal.Keybindings[0].Keys != "shift+enter" || legacy.Terminal.Keybindings[0].Action != "insert_newline" {
		t.Fatalf("legacy config should migrate default keybinding, got init=%v list=%+v", legacy.Terminal.KeybindingsInitialized, legacy.Terminal.Keybindings)
	}

	// 模拟旧版已写入的 builtin/WT shift+enter -> send_input(\n) 自动无缝升级为 insert_newline
	wtOld := Config{
		Terminal: TerminalConfig{
			KeybindingsInitialized: true,
			Keybindings: []TerminalKeybinding{
				{ID: "User.sendInput.DFCDAF06", Keys: "shift+enter", Action: "send_input", Input: `\n`},
			},
		},
	}
	wtOld.Normalize()
	if len(wtOld.Terminal.Keybindings) != 1 || wtOld.Terminal.Keybindings[0].Action != "insert_newline" {
		t.Fatalf("WT shift+enter \\n rule should migrate to insert_newline, got %+v", wtOld.Terminal.Keybindings)
	}

	// 用户显式清空全部规则（KeybindingsInitialized == true）后 Normalize 不得强行复活
	cleared := DefaultConfig()
	cleared.Terminal.Keybindings = nil
	cleared.Terminal.KeybindingsInitialized = true
	cleared.Normalize()
	if len(cleared.Terminal.Keybindings) != 0 {
		t.Fatalf("explicitly cleared keybindings should stay empty, got %+v", cleared.Terminal.Keybindings)
	}

	// Clone 必须深拷贝 Keybindings 切片
	cloned := cfg.Clone()
	cloned.Terminal.Keybindings[0].Keys = "alt+enter"
	if cfg.Terminal.Keybindings[0].Keys != "shift+enter" {
		t.Fatalf("Clone did not isolate Terminal.Keybindings slice")
	}
}

func TestTerminalSidebarDefaultsAndLegacyMigration(t *testing.T) {
	t.Parallel()

	def := DefaultConfig()
	if !def.Terminal.ShowSidebar || def.Terminal.SidebarCollapsed {
		t.Fatalf("default terminal config should open sidebar, got show=%v collapsed=%v", def.Terminal.ShowSidebar, def.Terminal.SidebarCollapsed)
	}
	if def.Terminal.SidebarShowGroups {
		t.Fatalf("default terminal sidebar should hide project groups (pure session list)")
	}

	// 旧版配置自动保存的 show_sidebar=false（且未标记 sidebar_pref_set）应在 Normalize 时升级为默认展开纯会话侧栏
	legacy := Config{
		Terminal: TerminalConfig{
			ShowSidebar:      false,
			SidebarCollapsed: true,
			SidebarPrefSet:   false,
		},
	}
	legacy.Normalize()
	if !legacy.Terminal.ShowSidebar || legacy.Terminal.SidebarCollapsed {
		t.Fatalf("legacy unpinned show_sidebar=false should migrate to open sidebar, got show=%v collapsed=%v", legacy.Terminal.ShowSidebar, legacy.Terminal.SidebarCollapsed)
	}
	if legacy.Terminal.SidebarShowGroups {
		t.Fatalf("migrated sidebar should keep SidebarShowGroups=false")
	}

	// 用户显式折叠侧栏（SidebarPrefSet=true）后，Normalize 必须保留用户的隐藏偏好
	explicit := DefaultConfig()
	explicit.Terminal.ShowSidebar = false
	explicit.Terminal.SidebarCollapsed = true
	explicit.Terminal.SidebarPrefSet = true
	explicit.Normalize()
	if explicit.Terminal.ShowSidebar || !explicit.Terminal.SidebarCollapsed {
		t.Fatalf("explicitly collapsed sidebar must stay hidden across Normalize, got show=%v collapsed=%v", explicit.Terminal.ShowSidebar, explicit.Terminal.SidebarCollapsed)
	}
}
