package wintweak

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestRecommendedDevExclusionsDeduplication(t *testing.T) {
	wsDir := t.TempDir()
	// 故意传入重复目录（含大小写与末尾斜杠差异）及危险根目录
	recs := RecommendedDevExclusions([]string{
		wsDir,
		wsDir + string(filepath.Separator),
		strings.ToUpper(wsDir),
		`C:\`,
		`/`,
	})

	wsMatches := 0
	for _, r := range recs {
		if dsNormPathKey(r.Path) == dsNormPathKey(wsDir) {
			wsMatches++
			if !r.Exists {
				t.Fatalf("expected workspace dir %s to report Exists=true", r.Path)
			}
		}
		if dsIsRootPath(r.Path) {
			t.Fatalf("root path must never be recommended for Defender exclusion: %q", r.Path)
		}
	}
	if wsMatches != 1 {
		t.Fatalf("expected workspace dir to be deduplicated to 1 entry, got %d in %+v", wsMatches, recs)
	}

	marked := MarkRecommendedExclusionStatus(recs, []string{strings.ToUpper(wsDir)})
	for _, r := range marked {
		if dsNormPathKey(r.Path) == dsNormPathKey(wsDir) && !r.AlreadyExcluded {
			t.Fatalf("expected case-insensitive AlreadyExcluded=true for %s", r.Path)
		}
	}
}

func TestBuildDefenderExclusionPSScriptEscapingAndInjectionSafety(t *testing.T) {
	// 单引号路径必须严格按 PowerShell 单引号字面量双写转义，且绝不发生命令注入
	script, err := BuildDefenderExclusionPSScript(
		[]string{`D:\dev\O'Reilly\repo`, `D:\dev\O'Reilly\repo`},
		[]string{`C:\Users\bob\it's_old`},
		`C:\Temp\res.json`,
	)
	if err != nil {
		t.Fatalf("BuildDefenderExclusionPSScript: %v", err)
	}
	if !strings.Contains(script, `Add-MpPreference -ExclusionPath 'D:\dev\O''Reilly\repo'`) {
		t.Fatalf("single quote not escaped properly in script:\n%s", script)
	}
	if strings.Count(script, "Add-MpPreference") != 1 {
		t.Fatalf("duplicate add paths should be deduplicated, got:\n%s", script)
	}
	if !strings.Contains(script, `Remove-MpPreference -ExclusionPath 'C:\Users\bob\it''s_old'`) {
		t.Fatalf("remove path not escaped properly in script:\n%s", script)
	}

	// 换行注入和整盘根路径必须被拒绝
	for _, bad := range []string{
		"C:\\dev\nRemove-Item -Recurse C:\\",
		"C:\\dev\r\nwhoami",
		"C:\\",
		"D:/",
		"",
	} {
		if _, err := BuildDefenderExclusionPSScript([]string{bad}, nil, `C:\Temp\res.json`); err == nil {
			t.Fatalf("expected unsafe path %q to be rejected", bad)
		}
	}
}

func TestDefenderSnapshotSerializationAndRollbackPlan(t *testing.T) {
	snap := DefenderExclusionSnapshot{
		Version:            1,
		PreviousExclusions: []string{`D:\code\projA`, `C:\Users\demo\.cargo`},
		Added:              []string{`D:\code\projB`},
		Removed:            []string{`C:\Users\demo\.cargo`},
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	var decoded DefenderExclusionSnapshot
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}

	current := []string{`d:\code\proja`, `D:\code\projB`}
	toAdd, toRemove := PlanDefenderRollback(current, decoded)
	if len(toAdd) != 1 || toAdd[0] != `C:\Users\demo\.cargo` {
		t.Fatalf("unexpected rollback toAdd: %+v", toAdd)
	}
	if len(toRemove) != 1 || toRemove[0] != `D:\code\projB` {
		t.Fatalf("unexpected rollback toRemove: %+v", toRemove)
	}
}

func TestStartupFolderReversibleToggleAndSnapshotRestore(t *testing.T) {
	startupDir := t.TempDir()
	snapDir := t.TempDir()
	lnkPath := filepath.Join(startupDir, "MyTool.lnk")
	if err := os.WriteFile(lnkPath, []byte("shortcut-payload"), 0o600); err != nil {
		t.Fatalf("write startup file: %v", err)
	}

	items := dsScanStartupFolder(startupDir, StartupScopeUser)
	if len(items) != 1 || !items[0].Enabled || items[0].Name != "MyTool.lnk" {
		t.Fatalf("unexpected scanned startup items: %+v", items)
	}

	// 1. 可逆禁用 -> 文件自动重命名为 .disabled 且留档快照
	snapMeta, err := SetStartupItemEnabled(context.Background(), items[0], false, snapDir)
	if err != nil {
		t.Fatalf("SetStartupItemEnabled(false): %v", err)
	}
	if snapMeta.SnapPath == "" {
		t.Fatalf("expected startup snapshot file to be created")
	}
	if _, err := os.Stat(lnkPath + ".disabled"); err != nil {
		t.Fatalf("expected disabled file to exist: %v", err)
	}
	if _, err := os.Stat(lnkPath); !os.IsNotExist(err) {
		t.Fatalf("expected original file to be renamed to .disabled")
	}

	// 验证扫描可识别已禁用项
	itemsAfter := dsScanStartupFolder(startupDir, StartupScopeUser)
	if len(itemsAfter) != 1 || itemsAfter[0].Enabled || itemsAfter[0].Name != "MyTool.lnk" {
		t.Fatalf("expected disabled item to still be visible as Enabled=false, got: %+v", itemsAfter)
	}

	// 2. 通过快照可逆恢复启用
	if _, err := RestoreStartupItemFromSnapshot(context.Background(), snapMeta.SnapPath, snapDir); err != nil {
		t.Fatalf("RestoreStartupItemFromSnapshot: %v", err)
	}
	if _, err := os.Stat(lnkPath); err != nil {
		t.Fatalf("expected restored original file to exist: %v", err)
	}
	if _, err := os.Stat(lnkPath + ".disabled"); !os.IsNotExist(err) {
		t.Fatalf("expected .disabled file to be removed after restore")
	}
}

func TestParseRegRunQueryAndScriptEscaping(t *testing.T) {
	sample := `
HKEY_CURRENT_USER\Software\Microsoft\Windows\CurrentVersion\Run
    OneDrive    REG_SZ    "C:\Users\demo\AppData\Local\Microsoft\OneDrive\OneDrive.exe" /background
    AgentDeck    REG_EXPAND_SZ    %LOCALAPPDATA%\Programs\agent_deck\agent_deck.exe --tray
`
	items := dsParseRegRunQuery(sample, dsRegHKCURun, StartupScopeUser, true)
	if len(items) != 2 {
		t.Fatalf("expected 2 reg startup items, got %d: %+v", len(items), items)
	}
	if items[0].Name != "OneDrive" || !strings.Contains(items[0].Command, "OneDrive.exe") {
		t.Fatalf("unexpected item[0]: %+v", items[0])
	}
	if items[1].Name != "AgentDeck" || items[1].Scope != StartupScopeUser || !items[1].Enabled {
		t.Fatalf("unexpected item[1]: %+v", items[1])
	}

	ps, err := BuildStartupRegTogglePSScript(StartupScopeMachine, "O'App", `"C:\Program Files\O'App\app.exe"`, false, `C:\Temp\out.json`)
	if err != nil {
		t.Fatalf("BuildStartupRegTogglePSScript: %v", err)
	}
	if !strings.Contains(ps, `$name = 'O''App'`) || !strings.Contains(ps, `HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\AgentDeck_DisabledRun`) {
		t.Fatalf("unexpected generated startup reg script:\n%s", ps)
	}
}

func TestMergeDefenderExclusionReadsPolicyMergeAndAccessDenied(t *testing.T) {
	// 1. Merges primary + policy paths with case-insensitive deduplication
	st := mergeDefenderExclusionReads(
		[]string{`D:\code\repo`, `C:\Users\dev\.cargo`},
		nil,
		[]string{`d:\code\repo`, `E:\policy_only`},
		nil,
	)
	if !st.Supported || st.NeedsAdmin || st.Error != "" {
		t.Fatalf("expected clean merged state, got %+v", st)
	}
	if len(st.Exclusions) != 3 {
		t.Fatalf("expected 3 deduplicated paths, got %+v", st.Exclusions)
	}

	// 2. Primary ERROR_ACCESS_DENIED (errno 5) + policy missing -> NeedsAdmin=true
	denied := mergeDefenderExclusionReads(nil, syscall.Errno(5), nil, os.ErrNotExist)
	if !denied.Supported || !denied.NeedsAdmin || denied.Error == "" {
		t.Fatalf("expected NeedsAdmin=true on ERROR_ACCESS_DENIED, got %+v", denied)
	}

	// 3. Primary ERROR_ACCESS_DENIED + readable policy -> NeedsAdmin=true while preserving policy paths
	partial := mergeDefenderExclusionReads(nil, syscall.Errno(5), []string{`E:\corp_policy`}, nil)
	if !partial.Supported || !partial.NeedsAdmin || len(partial.Exclusions) != 1 || partial.Exclusions[0] != `E:\corp_policy` {
		t.Fatalf("expected NeedsAdmin=true with preserved policy paths, got %+v", partial)
	}

	// 4. os.ErrPermission on policy key -> NeedsAdmin=true
	permDenied := mergeDefenderExclusionReads([]string{`D:\local`}, nil, nil, os.ErrPermission)
	if !permDenied.NeedsAdmin || len(permDenied.Exclusions) != 1 {
		t.Fatalf("expected NeedsAdmin=true on policy ErrPermission, got %+v", permDenied)
	}

	// 5. Both keys missing (NotExist) -> clean empty state, NeedsAdmin=false
	empty := mergeDefenderExclusionReads(nil, os.ErrNotExist, nil, syscall.Errno(2))
	if !empty.Supported || empty.NeedsAdmin || empty.Error != "" || len(empty.Exclusions) != 0 {
		t.Fatalf("expected clean empty state when keys do not exist, got %+v", empty)
	}
}
