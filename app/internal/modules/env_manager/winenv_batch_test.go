package envmgr

import (
	"errors"
	"reflect"
	"testing"

	envscan "agent_deck/internal/core/env"
)

func TestRemovePathEntriesByIndex(t *testing.T) {
	t.Parallel()
	raw := `C:\Tools;C:\Dup;D:\SDK\bin;C:\Dup;E:\Missing`
	// 仅删除索引 1（第一个 C:\Dup）和索引 4（E:\Missing），保留索引 3 的 C:\Dup 与原有顺序
	after, removed := RemovePathEntriesByIndex(raw, map[int]bool{1: true, 4: true, 99: true})
	wantAfter := []string{`C:\Tools`, `D:\SDK\bin`, `C:\Dup`}
	wantRemoved := []string{`C:\Dup`, `E:\Missing`}
	if !reflect.DeepEqual(after, wantAfter) {
		t.Fatalf("after = %v, want %v", after, wantAfter)
	}
	if !reflect.DeepEqual(removed, wantRemoved) {
		t.Fatalf("removed = %v, want %v", removed, wantRemoved)
	}

	emptyAfter, emptyRemoved := RemovePathEntriesByIndex("", map[int]bool{0: true})
	if len(emptyAfter) != 0 || len(emptyRemoved) != 0 {
		t.Fatalf("expected empty slices for blank PATH, got after=%v removed=%v", emptyAfter, emptyRemoved)
	}
}

func TestRemovePathTargetsFromRawAndIdentities(t *testing.T) {
	t.Parallel()
	// 场景 1：仅删第二条重复目录（Occurrence=1），同时保留确认期间新插入的 FreshSDK
	currentRaw := `C:\FreshSDK;C:\Dup;D:\SDK\bin;C:\Dup;E:\Keep`
	after, removed, err := RemovePathTargetsFromRaw(currentRaw, []PathRemovalTarget{
		{Scope: ScopeUser, Raw: `C:\Dup`, Occurrence: 1, Count: 2, ExpectedRaw: currentRaw},
	})
	if err != nil {
		t.Fatal(err)
	}
	wantAfter := []string{`C:\FreshSDK`, `C:\Dup`, `D:\SDK\bin`, `E:\Keep`}
	wantRemoved := []string{`C:\Dup`}
	if !reflect.DeepEqual(after, wantAfter) {
		t.Fatalf("after = %v, want %v", after, wantAfter)
	}
	if !reflect.DeepEqual(removed, wantRemoved) {
		t.Fatalf("removed = %v, want %v", removed, wantRemoved)
	}

	// 场景 2：确认期间第二条重复项已被外部删除，只剩一条 C:\Dup（Occurrence=0），不得误删仅存条目
	after2, removed2, err := RemovePathTargetsFromRaw(`C:\FreshSDK;C:\Dup`, []PathRemovalTarget{
		{Scope: ScopeUser, Raw: `C:\Dup`, Occurrence: 1, Count: 2, ExpectedRaw: currentRaw},
	})
	if !errors.Is(err, ErrEnvChanged) || len(removed2) != 0 || len(after2) != 0 {
		t.Fatalf("expected single remaining entry preserved, got after=%v removed=%v", after2, removed2)
	}

	// 场景 3：验证列表前插 X 后，B 的稳定身份键保持不变
	beforeItems := []PathItem{
		{Index: 0, Scope: ScopeUser, Raw: `C:\A`},
		{Index: 1, Scope: ScopeUser, Raw: `C:\B`},
		{Index: 2, Scope: ScopeUser, Raw: `C:\C`},
	}
	afterItems := []PathItem{
		{Index: 0, Scope: ScopeUser, Raw: `C:\X`},
		{Index: 1, Scope: ScopeUser, Raw: `C:\A`},
		{Index: 2, Scope: ScopeUser, Raw: `C:\B`},
		{Index: 3, Scope: ScopeUser, Raw: `C:\C`},
	}
	kBefore, _ := BuildPathItemIdentities(beforeItems)
	kAfter, _ := BuildPathItemIdentities(afterItems)
	if kBefore[1] != kAfter[2] || kBefore[1] == kAfter[1] {
		t.Fatalf("identity key drifted on list shift: before(B)=%q after(A)=%q after(B)=%q", kBefore[1], kAfter[1], kAfter[2])
	}
}

func TestBuildGlobalPkgBatchUninstallCommand(t *testing.T) {
	t.Parallel()
	winEnv := envscan.Environment{ID: "windows", Kind: envscan.KindWindows}
	wslEnv := envscan.Environment{ID: "wsl:Ubuntu", Kind: envscan.KindWSL}

	cases := []struct {
		name string
		env  envscan.Environment
		mgr  string
		pkgs []string
		want string
	}{
		{
			name: "npm_multi_with_scoped_and_dedup",
			env:  winEnv,
			mgr:  "npm",
			pkgs: []string{"@anthropic-ai/claude-code", "typescript", "@anthropic-ai/claude-code"},
			want: "npm uninstall -g '@anthropic-ai/claude-code' typescript",
		},
		{
			name: "pnpm_multi",
			env:  winEnv,
			mgr:  "pnpm",
			pkgs: []string{"@openai/codex", "tsx"},
			want: "pnpm remove -g '@openai/codex' tsx",
		},
		{
			name: "pip_windows",
			env:  winEnv,
			mgr:  "pip",
			pkgs: []string{"ruff", "black"},
			want: "python -m pip uninstall -y ruff black",
		},
		{
			name: "pip_wsl",
			env:  wslEnv,
			mgr:  "pip",
			pkgs: []string{"ruff", "black"},
			want: "python3 -m pip uninstall -y ruff black",
		},
		{
			name: "uv_tool_windows",
			env:  winEnv,
			mgr:  "uv_tool",
			pkgs: []string{"ruff", "httpie"},
			want: "uv tool uninstall ruff; uv tool uninstall httpie",
		},
		{
			name: "uv_tool_wsl",
			env:  wslEnv,
			mgr:  "uv_tool",
			pkgs: []string{"ruff", "httpie"},
			want: "uv tool uninstall ruff && uv tool uninstall httpie",
		},
		{
			name: "cargo_multi",
			env:  winEnv,
			mgr:  "cargo",
			pkgs: []string{"ripgrep", "fd-find"},
			want: "cargo uninstall ripgrep fd-find",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := BuildGlobalPkgBatchUninstallCommand(tc.env, tc.mgr, tc.pkgs)
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
