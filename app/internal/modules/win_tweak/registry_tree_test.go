package wintweak

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

const snapshotFeatureKey = `SYSTEM\CurrentControlSet\Control\FeatureManagement\Overrides\8\1694661260`

func TestRegistryTreeRollbackKeepsExistingKey(t *testing.T) {
	be := NewDemoBackend()
	be.System.BuildNumber = 26200
	if err := be.ApplyRegOps([]RegOp{{Root: "HKLM", Path: snapshotFeatureKey, Name: "EnabledState", Kind: RegDWORD, DWORDValue: 2}}); err != nil {
		t.Fatal(err)
	}
	svc := NewService(be, t.TempDir(), "", 15)
	ctx := context.Background()
	rep := svc.Scan(ctx)
	changed, err := svc.ApplySingle(ctx, rep.System, rep.States, "disable_start_webview2", "enabled")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.RollbackFromSnapshot(ctx, rep.System, changed.SnapshotPath); err != nil {
		t.Fatal(err)
	}
	v, err := be.ReadRegValue("HKLM", snapshotFeatureKey, "EnabledState")
	if err != nil || !v.ValExisted || v.DWORDValue != 2 {
		t.Errorf("rollback deleted existing EnabledState=2: existed=%v value=%d err=%v", v.ValExisted, v.DWORDValue, err)
	}
}

func TestRegistryTreeRollbackCanBeUndone(t *testing.T) {
	be := NewDemoBackend()
	be.System.BuildNumber = 26200
	if err := be.ApplyRegOps([]RegOp{{Root: "HKLM", Path: snapshotFeatureKey, Name: "EnabledState", Kind: RegDWORD, DWORDValue: 2}, {Root: "HKLM", Path: snapshotFeatureKey + `\nested\empty`, Kind: RegCreateKey}}); err != nil {
		t.Fatal(err)
	}
	svc := NewService(be, t.TempDir(), "", 15)
	ctx := context.Background()
	rep := svc.Scan(ctx)
	change, err := svc.ApplySingle(ctx, rep.System, rep.States, "disable_start_webview2", "enabled")
	if err != nil {
		t.Fatal(err)
	}
	undo, err := svc.RollbackFromSnapshot(ctx, rep.System, change.SnapshotPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.RollbackFromSnapshot(ctx, rep.System, undo.SnapshotPath); err != nil {
		t.Fatal(err)
	}
	value, err := be.ReadRegValue("HKLM", snapshotFeatureKey, "EnabledState")
	if err != nil || !value.ValExisted || value.DWORDValue != 1 {
		t.Fatalf("undo rollback state=%+v err=%v", value, err)
	}
	if exists, _ := be.RegKeyExists("HKLM", snapshotFeatureKey+`\nested\empty`); !exists {
		t.Fatal("empty nested registry key was lost")
	}
}

func TestLegacyWholeKeySnapshotIsRejectedWithoutMutation(t *testing.T) {
	be := NewDemoBackend()
	if err := be.ApplyRegOps([]RegOp{{Root: "HKLM", Path: snapshotFeatureKey, Name: "EnabledState", Kind: RegDWORD, DWORDValue: 1}}); err != nil {
		t.Fatal(err)
	}
	svc := NewService(be, t.TempDir(), "", 15)
	file := filepath.Join(t.TempDir(), "legacy.json")
	raw, err := json.Marshal(SnapshotPayload{SchemaVersion: 1, Changes: []SnapshotChange{{SpecID: "disable_start_webview2", BeforeValue: "disabled"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RollbackFromSnapshot(context.Background(), be.System, file); err == nil {
		t.Fatal("unsafe legacy snapshot was accepted")
	}
	value, _ := be.ReadRegValue("HKLM", snapshotFeatureKey, "EnabledState")
	if !value.ValExisted || value.DWORDValue != 1 {
		t.Fatal("legacy rollback modified current registry data")
	}
}

func TestRegistryTreeRollbackKeepsAdditionalValues(t *testing.T) {
	be := NewDemoBackend()
	be.System.BuildNumber = 26200
	if err := be.ApplyRegOps([]RegOp{
		{Root: "HKLM", Path: snapshotFeatureKey, Name: "EnabledState", Kind: RegDWORD, DWORDValue: 1},
		{Root: "HKLM", Path: snapshotFeatureKey, Name: "VariantPayload", Kind: RegDWORD, DWORDValue: 17},
	}); err != nil {
		t.Fatal(err)
	}
	svc := NewService(be, t.TempDir(), "", 15)
	ctx := context.Background()
	rep := svc.Scan(ctx)
	changed, err := svc.ApplySingle(ctx, rep.System, rep.States, "disable_start_webview2", "disabled")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.RollbackFromSnapshot(ctx, rep.System, changed.SnapshotPath); err != nil {
		t.Fatal(err)
	}
	v, err := be.ReadRegValue("HKLM", snapshotFeatureKey, "VariantPayload")
	if err != nil || !v.ValExisted || v.DWORDValue != 17 {
		t.Errorf("deleted key's extra value was not restored: existed=%v value=%d err=%v", v.ValExisted, v.DWORDValue, err)
	}
}
