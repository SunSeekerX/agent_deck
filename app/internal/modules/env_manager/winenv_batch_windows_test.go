//go:build windows

package envmgr

import (
	"errors"
	"os"
	"strings"
	"testing"

	winreg "golang.org/x/sys/windows/registry"
)

type fakeWinRegEnv struct {
	machine map[string]struct {
		val string
		typ uint32
	}
	user map[string]struct {
		val string
		typ uint32
	}
	failUserWrite      error
	failMachineRollbk  error
	machineWriteCount  int
	refreshCallCounter int
}

func newFakeWinRegEnv() *fakeWinRegEnv {
	return &fakeWinRegEnv{
		machine: map[string]struct {
			val string
			typ uint32
		}{},
		user: map[string]struct {
			val string
			typ uint32
		}{},
	}
}

func (f *fakeWinRegEnv) install(t *testing.T) {
	t.Helper()
	origRead := winReadSingleRegEnv
	origAdmin := winIsAdmin
	origDirect := winApplyRegDirect
	origElev := winApplyRegElevated
	origRefresh := winRefreshEnvironment
	t.Cleanup(func() {
		winReadSingleRegEnv = origRead
		winIsAdmin = origAdmin
		winApplyRegDirect = origDirect
		winApplyRegElevated = origElev
		winRefreshEnvironment = origRefresh
	})

	winIsAdmin = func() bool { return true }
	winRefreshEnvironment = func() int {
		f.refreshCallCounter++
		return 1
	}
	winReadSingleRegEnv = func(scope EnvVarScope, name string) (bool, string, uint32, error) {
		tbl := f.user
		if scope == ScopeMachine {
			tbl = f.machine
		}
		for k, v := range tbl {
			if strings.EqualFold(k, name) {
				return true, v.val, v.typ, nil
			}
		}
		return false, "", winreg.SZ, nil
	}
	winApplyRegDirect = func(root winreg.Key, _ string, changes []EnvVarChange) error {
		for _, ch := range changes {
			current, err := readWinEnvState(ch.Scope, ch.Name)
			if err != nil {
				return err
			}
			if ch.Expected == nil || !sameEnvState(current, *ch.Expected) {
				return envChangedError(ch.Name)
			}
		}
		if root == winreg.CURRENT_USER {
			if f.failUserWrite != nil {
				return f.failUserWrite
			}
			for _, ch := range changes {
				applyFakeChange(f.user, ch)
			}
			return nil
		}
		f.machineWriteCount++
		if f.machineWriteCount >= 2 && f.failMachineRollbk != nil {
			return f.failMachineRollbk
		}
		for _, ch := range changes {
			applyFakeChange(f.machine, ch)
		}
		return nil
	}
	winApplyRegElevated = func(changes []EnvVarChange) error {
		return winApplyRegDirect(winreg.LOCAL_MACHINE, winMachineEnvRegPath, changes)
	}
}

func applyFakeChange(tbl map[string]struct {
	val string
	typ uint32
}, ch EnvVarChange) {
	for k := range tbl {
		if strings.EqualFold(k, ch.Name) {
			delete(tbl, k)
			break
		}
	}
	if ch.Delete {
		return
	}
	vt := uint32(winreg.SZ)
	if ch.RegType == "REG_EXPAND_SZ" {
		vt = winreg.EXPAND_SZ
	}
	tbl[ch.Name] = struct {
		val string
		typ uint32
	}{val: ch.Value, typ: vt}
}

func TestRemovePathTargetsConfirmationConflictPreservesCurrentValues(t *testing.T) {
	fake := newFakeWinRegEnv()
	fake.user["Path"] = struct {
		val string
		typ uint32
	}{val: `C:\Keep;C:\RemoveMe;C:\RemovedElsewhere`, typ: winreg.EXPAND_SZ}
	fake.install(t)

	// 用户在打开确认框时选中删除 C:\RemoveMe（出现序号 0）
	target := PathRemovalTarget{Scope: ScopeUser, Raw: `C:\RemoveMe`, Occurrence: 0, Count: 1, ExpectedRaw: `C:\Keep;C:\RemoveMe;C:\RemovedElsewhere`}

	// 确认期间外部安装器新增 C:\FreshSDK，且其他操作移除了 C:\RemovedElsewhere
	fake.user["Path"] = struct {
		val string
		typ uint32
	}{val: `C:\Keep;C:\RemoveMe;C:\FreshSDK`, typ: winreg.EXPAND_SZ}

	snapDir := t.TempDir()
	res, err := RemovePathTargetsWithBackup([]PathRemovalTarget{target}, "remove RemoveMe", snapDir)
	if !errors.Is(err, ErrEnvChanged) || res.Changed || res.BackupPath != "" {
		t.Fatalf("expected cancellation before mutation, got %+v err=%v", res, err)
	}
	if got := fake.user["Path"].val; got != `C:\Keep;C:\RemoveMe;C:\FreshSDK` {
		t.Fatalf("confirmation conflict changed current PATH: %q", got)
	}
}

func TestApplyEnvBatchRollsBackMachineWhenUserWriteFails(t *testing.T) {
	fake := newFakeWinRegEnv()
	fake.machine["SYS_DEL"] = struct {
		val string
		typ uint32
	}{val: "sys-orig", typ: winreg.SZ}
	fake.user["USER_DEL"] = struct {
		val string
		typ uint32
	}{val: "user-orig", typ: winreg.SZ}
	fake.failUserWrite = errors.New("injected HKCU access denied")
	fake.install(t)

	snapDir := t.TempDir()
	res, err := DeleteEnvVarsBatchWithBackup([]EnvVarChange{
		{Scope: ScopeMachine, Name: "SYS_DEL", Delete: true},
		{Scope: ScopeUser, Name: "USER_DEL", Delete: true},
	}, snapDir)
	if err == nil {
		t.Fatal("expected error when HKCU write fails")
	}
	if res.Changed {
		t.Fatalf("expected Changed=false after successful machine rollback, got %+v", res)
	}
	if res.Detail != "rolled_back" {
		t.Fatalf("expected Detail=rolled_back, got %q", res.Detail)
	}
	if got, ok := fake.machine["SYS_DEL"]; !ok || got.val != "sys-orig" {
		t.Fatalf("expected SYS_DEL rolled back to sys-orig, got ok=%v val=%+v", ok, got)
	}
	if got, ok := fake.user["USER_DEL"]; !ok || got.val != "user-orig" {
		t.Fatalf("expected USER_DEL untouched, got ok=%v val=%+v", ok, got)
	}
	if _, statErr := os.Stat(res.BackupPath); statErr != nil {
		t.Fatalf("expected pre-change snapshot file preserved at %q: %v", res.BackupPath, statErr)
	}
}

func TestApplyEnvBatchReportsChangedTrueWhenRollbackAlsoFails(t *testing.T) {
	fake := newFakeWinRegEnv()
	fake.machine["SYS_DEL"] = struct {
		val string
		typ uint32
	}{val: "sys-orig", typ: winreg.SZ}
	fake.user["USER_DEL"] = struct {
		val string
		typ uint32
	}{val: "user-orig", typ: winreg.SZ}
	fake.failUserWrite = errors.New("injected HKCU write failure")
	fake.failMachineRollbk = errors.New("injected HKLM rollback failure")
	fake.install(t)

	snapDir := t.TempDir()
	res, err := DeleteEnvVarsBatchWithBackup([]EnvVarChange{
		{Scope: ScopeMachine, Name: "SYS_DEL", Delete: true},
		{Scope: ScopeUser, Name: "USER_DEL", Delete: true},
	}, snapDir)
	if err == nil {
		t.Fatal("expected error when HKCU write and rollback both fail")
	}
	if !res.Changed || res.Detail != "partial" {
		t.Fatalf("expected Changed=true and Detail=partial when rollback fails, got %+v", res)
	}
	if res.BackupPath == "" {
		t.Fatal("expected BackupPath populated for one-click recovery")
	}
	if fake.refreshCallCounter == 0 {
		t.Fatal("expected RefreshWindowsEnvironment called after partial commit")
	}
	if _, ok := fake.machine["SYS_DEL"]; ok {
		t.Fatal("expected SYS_DEL reflects partial delete when rollback failed")
	}
}

func putFakeEnv(f *fakeWinRegEnv, scope EnvVarScope, name, value string) {
	table := f.user
	if scope == ScopeMachine {
		table = f.machine
	}
	applyFakeChange(table, EnvVarChange{Scope: scope, Name: name, Value: value, RegType: "REG_EXPAND_SZ"})
}

func TestRemovePathTargetsRejectsAmbiguousDuplicateBatch(t *testing.T) {
	for _, occ := range []int{0, 1} {
		t.Run(string(rune('0'+occ)), func(t *testing.T) {
			f := newFakeWinRegEnv()
			f.install(t)
			putFakeEnv(f, ScopeMachine, "Path", `C:\Keep;C:\Remove`)
			putFakeEnv(f, ScopeUser, "Path", `C:\B;C:\A`)
			res, err := RemovePathTargetsWithBackup([]PathRemovalTarget{
				{Scope: ScopeMachine, Raw: `C:\Remove`, Occurrence: 0, Count: 1, ExpectedRaw: `C:\Keep;C:\Remove`},
				{Scope: ScopeUser, Raw: `C:\A`, Occurrence: occ, Count: 2, ExpectedRaw: `C:\A;C:\B;C:\A`},
			}, "remove", t.TempDir())
			if !errors.Is(err, ErrEnvChanged) || res.Changed {
				t.Fatalf("expected whole-batch conflict: result=%+v err=%v", res, err)
			}
			if f.machine["Path"].val != `C:\Keep;C:\Remove` || f.user["Path"].val != `C:\B;C:\A` {
				t.Fatal("ambiguous batch changed a scope")
			}
		})
	}
}

func TestRemovePathTargetsChecksVersionAfterElevation(t *testing.T) {
	f := newFakeWinRegEnv()
	f.install(t)
	putFakeEnv(f, ScopeMachine, "Path", `C:\Keep;C:\Remove`)
	winIsAdmin = func() bool { return false }
	elevate := winApplyRegElevated
	winApplyRegElevated = func(changes []EnvVarChange) error {
		putFakeEnv(f, ScopeMachine, "Path", f.machine["Path"].val+`;C:\FreshSDK`)
		return elevate(changes)
	}
	res, err := RemovePathTargetsWithBackup([]PathRemovalTarget{{Scope: ScopeMachine, Raw: `C:\Remove`, Count: 1, ExpectedRaw: `C:\Keep;C:\Remove`}}, "remove", t.TempDir())
	if !errors.Is(err, ErrEnvChanged) || res.Detail != "conflict" {
		t.Fatalf("expected conflict after UAC: %+v %v", res, err)
	}
	if f.machine["Path"].val != `C:\Keep;C:\Remove;C:\FreshSDK` {
		t.Fatalf("external addition overwritten: %q", f.machine["Path"].val)
	}
}

func TestRemovePathTargetsChecksVersionBeforeBackup(t *testing.T) {
	f := newFakeWinRegEnv()
	f.install(t)
	putFakeEnv(f, ScopeUser, "Path", `C:\Keep;C:\Remove`)
	read := winReadSingleRegEnv
	calls := 0
	winReadSingleRegEnv = func(scope EnvVarScope, name string) (bool, string, uint32, error) {
		calls++
		if calls == 2 {
			putFakeEnv(f, ScopeUser, "Path", `C:\Keep;C:\Remove;C:\FreshSDK`)
		}
		return read(scope, name)
	}
	_, err := RemovePathTargetsWithBackup([]PathRemovalTarget{{Scope: ScopeUser, Raw: `C:\Remove`, Count: 1, ExpectedRaw: `C:\Keep;C:\Remove`}}, "remove", t.TempDir())
	if !errors.Is(err, ErrEnvChanged) {
		t.Fatalf("expected conflict, got %v", err)
	}
	if f.user["Path"].val != `C:\Keep;C:\Remove;C:\FreshSDK` {
		t.Fatal("planning version was not preserved")
	}
}

func TestEnvCompensationPreservesConcurrentEdit(t *testing.T) {
	f := newFakeWinRegEnv()
	f.install(t)
	putFakeEnv(f, ScopeMachine, "Path", `C:\Keep;C:\Remove`)
	putFakeEnv(f, ScopeUser, "Path", `C:\UserKeep;C:\UserRemove`)
	f.failUserWrite = errors.New("injected user write failure")
	winIsAdmin = func() bool { return false }
	elevate := winApplyRegElevated
	calls := 0
	winApplyRegElevated = func(changes []EnvVarChange) error {
		calls++
		if calls == 2 {
			putFakeEnv(f, ScopeMachine, "Path", f.machine["Path"].val+`;C:\ConcurrentSDK`)
		}
		return elevate(changes)
	}
	user, machine := []string{`C:\UserKeep`}, []string{`C:\Keep`}
	res, err := UpdateBothScopePathEntriesWithBackup(&user, &machine, "remove", t.TempDir())
	if !errors.Is(err, ErrEnvChanged) || !res.Changed || res.Detail != "conflict" {
		t.Fatalf("expected visible partial conflict, got %+v %v", res, err)
	}
	if f.machine["Path"].val != `C:\Keep;C:\ConcurrentSDK` {
		t.Fatalf("compensation overwrote concurrent data: %q", f.machine["Path"].val)
	}
	if f.user["Path"].val != `C:\UserKeep;C:\UserRemove` {
		t.Fatal("user scope changed after failure")
	}
}

func TestEnvBatchReportsRemainingChangesAfterWriterFailure(t *testing.T) {
	cases := []struct {
		name  string
		scope EnvVarScope
		mixed bool
	}{{"machine", ScopeMachine, false}, {"user", ScopeUser, false}, {"mixed_user", ScopeUser, true}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeWinRegEnv()
			f.install(t)
			putFakeEnv(f, tc.scope, "FIRST", "first-original")
			putFakeEnv(f, tc.scope, "SECOND", "second-original")
			var changes []EnvVarChange
			if tc.mixed {
				putFakeEnv(f, ScopeMachine, "SYS", "system-original")
				changes = append(changes, EnvVarChange{Scope: ScopeMachine, Name: "SYS", Delete: true})
			}
			changes = append(changes, EnvVarChange{Scope: tc.scope, Name: "FIRST", Delete: true}, EnvVarChange{Scope: tc.scope, Name: "SECOND", Delete: true})
			direct := winApplyRegDirect
			injected := false
			winApplyRegDirect = func(root winreg.Key, path string, batch []EnvVarChange) error {
				matches := (tc.scope == ScopeMachine && root == winreg.LOCAL_MACHINE) || (tc.scope == ScopeUser && root == winreg.CURRENT_USER)
				if matches && !injected && len(batch) > 1 {
					injected = true
					if err := direct(root, path, batch[:1]); err != nil {
						return err
					}
					return errors.New("injected missing receipt after first change")
				}
				return direct(root, path, batch)
			}
			res, err := DeleteEnvVarsBatchWithBackup(changes, t.TempDir())
			if err == nil || !res.Changed || res.Detail != "partial" || !res.Refreshed || res.BackupPath == "" {
				t.Fatalf("remaining changes were hidden: %+v err=%v", res, err)
			}
			if tc.mixed && f.machine["SYS"].val != "system-original" {
				t.Fatal("committed machine scope not compensated")
			}
		})
	}
}

func TestEnvBatchFailsClosedWithoutReadableStateOrBackup(t *testing.T) {
	f := newFakeWinRegEnv()
	f.install(t)
	putFakeEnv(f, ScopeUser, "VAR", "original")
	read := winReadSingleRegEnv
	winReadSingleRegEnv = func(EnvVarScope, string) (bool, string, uint32, error) { return false, "", 0, os.ErrPermission }
	if _, err := DeleteEnvVarsBatchWithBackup([]EnvVarChange{{Scope: ScopeUser, Name: "VAR"}}, t.TempDir()); err == nil {
		t.Fatal("read error was ignored")
	}
	winReadSingleRegEnv = read
	if _, err := DeleteEnvVarsBatchWithBackup([]EnvVarChange{{Scope: ScopeUser, Name: "VAR"}}, ""); err == nil {
		t.Fatal("missing backup was ignored")
	}
	if f.user["VAR"].val != "original" {
		t.Fatal("failed preflight wrote the registry")
	}
}

func TestRemovePathTargetsWithBackupUnchangedConfirmation(t *testing.T) {
	f := newFakeWinRegEnv()
	f.install(t)
	putFakeEnv(f, ScopeUser, "Path", `C:\Keep;C:\Remove`)
	res, err := RemovePathTargetsWithBackup([]PathRemovalTarget{{Scope: ScopeUser, Raw: `C:\Remove`, Count: 1, ExpectedRaw: `C:\Keep;C:\Remove`}}, "remove", t.TempDir())
	if err != nil || !res.Changed || res.BackupPath == "" {
		t.Fatalf("unchanged confirmation failed: %+v %v", res, err)
	}
	if f.user["Path"].val != `C:\Keep` {
		t.Fatal("wrong removal result")
	}
	if _, err := os.Stat(res.BackupPath); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteEnvVarsRejectsChangedConfirmation(t *testing.T) {
	f := newFakeWinRegEnv()
	f.install(t)
	putFakeEnv(f, ScopeUser, "FIRST", "original")
	putFakeEnv(f, ScopeUser, "SECOND", "external")
	targets := []EnvVarChange{}
	for _, name := range []string{"FIRST", "SECOND"} {
		targets = append(targets, EnvVarChange{Scope: ScopeUser, Name: name, Delete: true, Expected: &EnvSnapshotVarState{Scope: ScopeUser, Name: name, Existed: true, Value: "original", RegType: "REG_EXPAND_SZ"}})
	}
	res, err := DeleteEnvVarsBatchWithBackup(targets, t.TempDir())
	if !errors.Is(err, ErrEnvChanged) || res.Changed {
		t.Fatalf("expected whole-batch conflict: %+v %v", res, err)
	}
	if f.user["FIRST"].val != "original" || f.user["SECOND"].val != "external" {
		t.Fatal("confirmation conflict changed registry values")
	}
}
