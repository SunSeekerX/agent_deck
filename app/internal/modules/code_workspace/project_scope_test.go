package codews

import (
	"os"
	"path/filepath"
	"testing"
)

func TestListDirEntriesWithMetaDetectsHiddenGitAndContainer(t *testing.T) {
	t.Parallel()

	container := t.TempDir()
	projA := filepath.Join(container, "agent_deck")
	projB := filepath.Join(container, "typora")
	if err := os.MkdirAll(filepath.Join(projA, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(projB, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projB, "package.json"), []byte(`{"name":"typora"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// 容器目录不含项目根标识
	entries, meta, err := ListDirEntriesWithMeta(container, false)
	if err != nil {
		t.Fatalf("ListDirEntriesWithMeta(container): %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("container entries = %d, want 2", len(entries))
	}
	if meta.HasGit || meta.HasProjectMarker {
		t.Fatalf("container should not have project markers, got %+v", meta)
	}

	// 即使 showHidden=false 过滤了 .git 显示，meta 仍必须准确探测到 HasGit & HasProjectMarker
	entriesA, metaA, err := ListDirEntriesWithMeta(projA, false)
	if err != nil {
		t.Fatalf("ListDirEntriesWithMeta(projA): %v", err)
	}
	for _, e := range entriesA {
		if e.Name == ".git" {
			t.Fatal("showHidden=false should still hide .git from visible entries")
		}
	}
	if !metaA.HasGit || !metaA.HasProjectMarker {
		t.Fatalf("projA meta = %+v, want HasGit=true HasProjectMarker=true", metaA)
	}

	// DetectDirMeta 应识别 package.json
	metaB, err := DetectDirMeta(projB)
	if err != nil {
		t.Fatalf("DetectDirMeta(projB): %v", err)
	}
	if metaB.HasGit || !metaB.HasProjectMarker {
		t.Fatalf("projB meta = %+v, want HasGit=false HasProjectMarker=true", metaB)
	}
}

func TestDirChainBetweenWindowsAndWSL(t *testing.T) {
	t.Parallel()

	winChain := DirChainBetween(`D:\code\ssx`, `d:\CODE\ssx\agent_deck\app\internal`)
	if len(winChain) != 3 {
		t.Fatalf("winChain = %v, want 3 steps", winChain)
	}
	if winChain[0] != `D:\code\ssx\agent_deck` || winChain[2] != `D:\code\ssx\agent_deck\app\internal` {
		t.Fatalf("unexpected winChain: %v", winChain)
	}

	wslChain := DirChainBetween(`\\wsl.localhost\Ubuntu\home\ssx`, `\\wsl.localhost\Ubuntu\home\ssx\Repo\sub`)
	if len(wslChain) != 2 || wslChain[0] != `\\wsl.localhost\Ubuntu\home\ssx\Repo` {
		t.Fatalf("unexpected wslChain: %v", wslChain)
	}
	// WSL 原生 Linux 路径区分大小写：大小写不同时不得视作子树
	if mismatch := DirChainBetween(`\\wsl.localhost\Ubuntu\home\ssx\Repo`, `\\wsl.localhost\Ubuntu\home\ssx\repo\sub`); len(mismatch) != 0 {
		t.Fatalf("WSL case mismatch should return empty chain, got %v", mismatch)
	}
	// 同路径或越界路径返回 nil
	if same := DirChainBetween(`D:\code\ssx`, `D:\code\ssx`); len(same) != 0 {
		t.Fatalf("same dir chain = %v, want empty", same)
	}
	if outside := DirChainBetween(`D:\code\ssx`, `D:\code\other\proj`); len(outside) != 0 {
		t.Fatalf("outside dir chain = %v, want empty", outside)
	}
}

func TestResolveSmartTerminalScopeDir(t *testing.T) {
	t.Parallel()

	containers := map[string]bool{
		PathKey(`D:\code`):     true,
		PathKey(`D:\code\ssx`): true,
	}
	ownGit := map[string]bool{
		PathKey(`D:\code\ssx\agent_deck`):                  true,
		PathKey(`D:\code\ssx\agent_deck\sub_git_repo`):     true,
		PathKey(`D:\code\single_proj`):                     true,
		PathKey(`D:\code\single_proj\nested_submodule`):    true,
	}
	dedicated := map[string]bool{
		PathKey(`D:\code\single_proj\services\worker`): true,
	}
	explicit := map[string]bool{
		PathKey(`D:\code\ssx\agent_deck\website`): true,
	}
	cb := SmartScopeCallbacks{
		IsContainer:        func(d string) bool { return containers[PathKey(d)] },
		IsOwnProjectSubdir: func(d string) bool { return ownGit[PathKey(d)] },
		HasDedicatedTerm:   func(d string) bool { return dedicated[PathKey(d)] },
		IsExplicitScope:    func(d string) bool { return explicit[PathKey(d)] },
	}

	cases := []struct {
		name     string
		root     string
		selected string
		wantDir  string
		wantSub  bool
	}{
		{
			name:     "container_direct_child_project",
			root:     `D:\code\ssx`,
			selected: `D:\code\ssx\agent_deck`,
			wantDir:  `D:\code\ssx\agent_deck`,
			wantSub:  true,
		},
		{
			name:     "container_deep_source_keeps_child_project",
			root:     `D:\code\ssx`,
			selected: `D:\code\ssx\agent_deck\app\internal\kit`,
			wantDir:  `D:\code\ssx\agent_deck`,
			wantSub:  true,
		},
		{
			name:     "nested_two_level_containers",
			root:     `D:\code`,
			selected: `D:\code\ssx\typora\themes`,
			wantDir:  `D:\code\ssx\typora`,
			wantSub:  true,
		},
		{
			name:     "container_explicit_focused_subdir_wins",
			root:     `D:\code\ssx`,
			selected: `D:\code\ssx\agent_deck\website`,
			wantDir:  `D:\code\ssx\agent_deck\website`,
			wantSub:  true,
		},
		{
			name:     "container_nested_git_subrepo_wins",
			root:     `D:\code\ssx`,
			selected: `D:\code\ssx\agent_deck\sub_git_repo\src`,
			wantDir:  `D:\code\ssx\agent_deck\sub_git_repo`,
			wantSub:  true,
		},
		{
			name:     "single_project_ordinary_src_stays_at_root",
			root:     `D:\code\single_proj`,
			selected: `D:\code\single_proj\src\components`,
			wantDir:  `D:\code\single_proj`,
			wantSub:  false,
		},
		{
			name:     "single_project_dedicated_term_subdir_isolates",
			root:     `D:\code\single_proj`,
			selected: `D:\code\single_proj\services\worker`,
			wantDir:  `D:\code\single_proj\services\worker`,
			wantSub:  true,
		},
		{
			name:     "single_project_nested_git_repo_isolates",
			root:     `D:\code\single_proj`,
			selected: `D:\code\single_proj\nested_submodule\pkg`,
			wantDir:  `D:\code\single_proj\nested_submodule`,
			wantSub:  true,
		},
		{
			name:     "root_selected_returns_root",
			root:     `D:\code\ssx`,
			selected: "",
			wantDir:  `D:\code\ssx`,
			wantSub:  false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotDir, gotSub := ResolveSmartTerminalScopeDir(tc.root, tc.selected, cb)
			if gotSub != tc.wantSub || PathKey(gotDir) != PathKey(tc.wantDir) {
				t.Fatalf("ResolveSmartTerminalScopeDir(%q, %q) = (%q, %v), want (%q, %v)",
					tc.root, tc.selected, gotDir, gotSub, tc.wantDir, tc.wantSub)
			}
		})
	}
}
