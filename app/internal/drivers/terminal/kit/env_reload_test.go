package termkit

import (
	"strings"
	"testing"
)

func envSliceToMap(env []string) map[string]string {
	m := make(map[string]string, len(env))
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if ok {
			m[k] = v
		}
	}
	return m
}

func envSliceLookupCI(env []string, key string) (string, bool) {
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if ok && strings.EqualFold(k, key) {
			return v, true
		}
	}
	return "", false
}

func TestMergeEnvLayersTwoPassExpansionAndIsolation(t *testing.T) {
	// 故意在进程环境中放置干扰项，验证 Pass 1 仅基于新构建的 map 展开而非污染自当前进程。
	t.Setenv("AGENT_DECK_PROC_ONLY_SENTINEL", "SHOULD_NOT_EXPAND")

	base := map[string]string{
		"SystemRoot":   `C:\Windows`,
		"USERPROFILE":  `C:\Users\ssx`,
		"ProgramFiles": `C:\Program Files`,
	}

	layers := []EnvRegistryLayer{
		{
			Name: "HKLM\\Environment",
			Entries: []EnvRegistryEntry{
				// 故意将依赖 JAVA_HOME 的 REG_EXPAND_SZ 与 REG_SZ 形态的 Path 排在 JAVA_HOME 前面，
				// 验证同层内 Pass 0 先装载全部 REG_SZ、Pass 1 再统一展开。
				{Name: "TOOLS_BIN", Value: `%JAVA_HOME%\bin;%ProgramFiles%\Tools`, Expand: true},
				{Name: "Path", Value: `%SystemRoot%\System32;;%JAVA_HOME%\bin;%AGENT_DECK_PROC_ONLY_SENTINEL%`, Expand: false},
				{Name: "LITERAL_SZ", Value: `%SystemRoot%\stay_literal`, Expand: false},
				{Name: "JAVA_HOME", Value: `C:\SDK\jdk21`, Expand: false},
				{Name: "UNDEF_REF", Value: `%DOES_NOT_EXIST%\sub`, Expand: true},
			},
		},
	}

	merged := MergeEnvLayers(base, layers)
	m := envSliceToMap(merged)

	if got, want := m["TOOLS_BIN"], `C:\SDK\jdk21\bin;C:\Program Files\Tools`; got != want {
		t.Fatalf("TOOLS_BIN = %q, want %q", got, want)
	}
	if got, want := m["LITERAL_SZ"], `%SystemRoot%\stay_literal`; got != want {
		t.Fatalf("non-path REG_SZ must not expand: got %q, want %q", got, want)
	}
	if got, want := m["UNDEF_REF"], `%DOES_NOT_EXIST%\sub`; got != want {
		t.Fatalf("undefined var ref must be preserved literally: got %q, want %q", got, want)
	}
	pathVal, ok := envSliceLookupCI(merged, "Path")
	if !ok {
		t.Fatalf("missing Path in merged env: %v", merged)
	}
	// Path 即使以 REG_SZ 存储也要展开已知变量，且绝不从当前进程泄露 AGENT_DECK_PROC_ONLY_SENTINEL
	wantPath := `C:\Windows\System32;C:\SDK\jdk21\bin;%AGENT_DECK_PROC_ONLY_SENTINEL%`
	if pathVal != wantPath {
		t.Fatalf("Path = %q, want %q", pathVal, wantPath)
	}
}

func TestMergeEnvLayersPathConcatDedupAndVolatileOverride(t *testing.T) {
	base := map[string]string{
		"SystemRoot":  `C:\Windows`,
		"USERPROFILE": `C:\Users\ssx`,
	}

	layers := []EnvRegistryLayer{
		{
			Name: "HKLM\\Environment",
			Entries: []EnvRegistryEntry{
				{Name: "Path", Value: `;%SystemRoot%\System32;;%SystemRoot%\;C:\Shared\Bin;`, Expand: true},
				{Name: "LibPath", Value: `C:\SysLib;;`, Expand: false},
				{Name: "Os2LibPath", Value: `C:\Os2Sys`, Expand: false},
				{Name: "TEMP", Value: `%SystemRoot%\TEMP`, Expand: true},
				{Name: "APP_MODE", Value: "system", Expand: false},
			},
		},
		{
			Name: "HKCU\\Environment",
			Entries: []EnvRegistryEntry{
				// 包含大小写差异、尾斜杠差异、自引用 %Path% 与空分号
				{Name: "PATH", Value: `%Path%;c:\windows\system32\;C:\Windows;%USERPROFILE%\bin;;C:\Shared\Bin\`, Expand: true},
				{Name: "LIBPATH", Value: `c:\syslib;C:\UserLib`, Expand: false},
				{Name: "OS2LIBPATH", Value: `C:\Os2User`, Expand: false},
				{Name: "TEMP", Value: `%USERPROFILE%\AppData\Local\Temp`, Expand: true},
				{Name: "TMP", Value: `%USERPROFILE%\AppData\Local\Temp`, Expand: true},
				{Name: "APP_MODE", Value: "user", Expand: false},
				{Name: "SESSION_TAG", Value: "from_user", Expand: false},
			},
		},
		{
			Name: "HKCU\\Volatile Environment",
			Entries: []EnvRegistryEntry{
				{Name: "APP_MODE", Value: "volatile", Expand: false},
				{Name: "SESSION_TAG", Value: "from_volatile", Expand: false},
				{Name: "VOL_EXPAND", Value: `%USERPROFILE%\vol`, Expand: true},
			},
		},
		{
			Name: "HKCU\\Volatile Environment\\2",
			Entries: []EnvRegistryEntry{
				{Name: "SESSION_TAG", Value: "from_session_2", Expand: false},
				{Name: "CLIENTNAME", Value: "RDP-HOST", Expand: false},
			},
		},
	}

	merged := mergeEnvLayersWithShortPath(base, layers, func(p string) string {
		if strings.Contains(p, `Users\ssx`) {
			return `C:\Users\SSX~1\AppData\Local\Temp`
		}
		return p
	})

	pathVal, _ := envSliceLookupCI(merged, "Path")
	wantPath := `C:\Windows\System32;C:\Windows\;C:\Shared\Bin;C:\Users\ssx\bin`
	if pathVal != wantPath {
		t.Fatalf("Path = %q, want %q", pathVal, wantPath)
	}

	libPath, _ := envSliceLookupCI(merged, "LibPath")
	if want := `C:\SysLib;C:\UserLib`; libPath != want {
		t.Fatalf("LibPath = %q, want %q", libPath, want)
	}

	os2LibPath, _ := envSliceLookupCI(merged, "Os2LibPath")
	if want := `C:\Os2Sys;C:\Os2User`; os2LibPath != want {
		t.Fatalf("Os2LibPath = %q, want %q", os2LibPath, want)
	}

	if got, _ := envSliceLookupCI(merged, "APP_MODE"); got != "volatile" {
		t.Fatalf("APP_MODE = %q, want volatile", got)
	}
	if got, _ := envSliceLookupCI(merged, "SESSION_TAG"); got != "from_session_2" {
		t.Fatalf("SESSION_TAG = %q, want from_session_2", got)
	}
	if got, _ := envSliceLookupCI(merged, "CLIENTNAME"); got != "RDP-HOST" {
		t.Fatalf("CLIENTNAME = %q, want RDP-HOST", got)
	}
	if got, _ := envSliceLookupCI(merged, "VOL_EXPAND"); got != `C:\Users\ssx\vol` {
		t.Fatalf("VOL_EXPAND = %q, want %q", got, `C:\Users\ssx\vol`)
	}
	if got, _ := envSliceLookupCI(merged, "TEMP"); got != `C:\Users\SSX~1\AppData\Local\Temp` {
		t.Fatalf("TEMP short path = %q", got)
	}
	if got, _ := envSliceLookupCI(merged, "TMP"); got != `C:\Users\SSX~1\AppData\Local\Temp` {
		t.Fatalf("TMP short path = %q", got)
	}

	// 验证最终输出按大小写不敏感去重且无重复 Path/PATH
	pathCount := 0
	for _, kv := range merged {
		if k, _, ok := strings.Cut(kv, "="); ok && strings.EqualFold(k, "Path") {
			pathCount++
		}
	}
	if pathCount != 1 {
		t.Fatalf("expected exactly 1 Path entry, got %d", pathCount)
	}
}

func TestInjectTerminalSessionEnvAndWSLEnvExcludesPath(t *testing.T) {
	base := []string{
		"path=C:\\Windows\\System32",
		"TERM=dumb",
		"WSLENV=USERPROFILE/p:MY_FLAG/u",
		"INVALID_NO_EQUALS",
	}

	out := InjectTerminalSessionEnv(
		base,
		"{11111111-2222-3333-4444-555555555555}",
		"{61c54bbd-c2c6-5271-96e7-009a87ff44bf}",
		map[string]string{
			"TERM":    "xterm-256color",
			"PATH":    `C:\Custom\Bin;C:\Windows\System32`,
			"MY_FLAG": "enabled",
			"FOO_BAR": "42",
			"WSLENV":  "PATH/l:EXTRA_VAR/u",
		},
	)

	if got, _ := envSliceLookupCI(out, "WT_SESSION"); got != "11111111-2222-3333-4444-555555555555" {
		t.Fatalf("WT_SESSION = %q, want brace-stripped UUID", got)
	}
	if got, _ := envSliceLookupCI(out, "WT_PROFILE_ID"); got != "{61c54bbd-c2c6-5271-96e7-009a87ff44bf}" {
		t.Fatalf("WT_PROFILE_ID = %q", got)
	}
	if got, _ := envSliceLookupCI(out, "TERM"); got != "xterm-256color" {
		t.Fatalf("TERM = %q, want xterm-256color", got)
	}
	if got, _ := envSliceLookupCI(out, "PATH"); got != `C:\Custom\Bin;C:\Windows\System32` {
		t.Fatalf("PATH = %q, want custom Windows PATH", got)
	}

	wslEnv, ok := envSliceLookupCI(out, "WSLENV")
	if !ok {
		t.Fatalf("expected WSLENV in result: %v", out)
	}
	tokens := strings.Split(wslEnv, ":")
	tokenSet := make(map[string]bool, len(tokens))
	for _, tok := range tokens {
		name, _, _ := strings.Cut(tok, "/")
		if strings.EqualFold(name, "PATH") {
			t.Fatalf("WSLENV must strictly exclude PATH, got %q", wslEnv)
		}
		if strings.EqualFold(name, "WSLENV") {
			t.Fatalf("WSLENV must never contain WSLENV itself, got %q", wslEnv)
		}
		tokenSet[tok] = true
	}
	for _, wantTok := range []string{"USERPROFILE/p", "MY_FLAG/u", "EXTRA_VAR/u", "WT_SESSION", "WT_PROFILE_ID", "FOO_BAR", "TERM"} {
		if !tokenSet[wantTok] {
			t.Fatalf("WSLENV = %q missing expected entry %q", wslEnv, wantTok)
		}
	}
	// MY_FLAG 已有 MY_FLAG/u，不得重复追加裸 MY_FLAG
	if tokenSet["MY_FLAG"] {
		t.Fatalf("WSLENV = %q should not duplicate MY_FLAG when MY_FLAG/u already exists", wslEnv)
	}

	// 验证大小写不敏感去重且全局排序
	seen := make(map[string]bool, len(out))
	prevUpper := ""
	for _, kv := range out {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			t.Fatalf("malformed env entry %q", kv)
		}
		u := strings.ToUpper(k)
		if seen[u] {
			t.Fatalf("duplicate case-insensitive key %q in %v", k, out)
		}
		seen[u] = true
		if prevUpper > u {
			t.Fatalf("env slice not sorted case-insensitively: %q came after %q", u, prevUpper)
		}
		prevUpper = u
	}
}

func TestRegenerateWindowsEnvironmentSmoke(t *testing.T) {
	env := RegenerateWindowsEnvironment()
	if len(env) == 0 {
		t.Fatalf("RegenerateWindowsEnvironment returned empty slice")
	}
	for _, kv := range env {
		if idx := strings.IndexByte(kv, '='); idx <= 0 {
			t.Fatalf("unexpected malformed env entry: %q", kv)
		}
	}
}
