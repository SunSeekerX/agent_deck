package junkcleaner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/drivers/winclean"
	"agent_deck/internal/drivers/windrv"
	"agent_deck/internal/kit/winfs"
)

func TestRecycleBinClearedBeforeOtherCleanup(t *testing.T) {
	for _, scenario := range []struct {
		name   string
		cancel bool
	}{{"complete_batch", false}, {"cancel_after_empty_bin", true}} {
		t.Run(scenario.name, func(t *testing.T) {
			cancelAfterBin := scenario.cancel
			dir := t.TempDir()
			path := filepath.Join(dir, "old.tmp")
			if err := os.WriteFile(path, []byte("cache"), 0600); err != nil {
				t.Fatal(err)
			}
			items := []ScannedItem{
				{Rule: CleanRule{ID: "temp", Kind: KindDirTree, Targets: []TargetDirSpec{{AllowedRoot: dir, Path: dir, Recurse: true, KeepRoot: true}}}},
				{Rule: CleanRule{ID: "bin", Kind: KindRecycleBin}, SizeBytes: 7, FileCount: 1},
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			engine := NewEngine(t.TempDir(), nil)
			calls := 0
			engine.emptyRecycleBin = func(string) error {
				calls++
				if _, err := os.Stat(path); err != nil {
					t.Fatalf("file was already deleted before emptying recycle bin: %v", err)
				}
				if cancelAfterBin {
					cancel()
				}
				return nil
			}
			var order []string
			mode := "permanent"
			if cancelAfterBin {
				mode = "recycle"
			}
			result := engine.ExecuteClean(ctx, items, mode, "", func(id string, _, _ int) { order = append(order, id) })
			if calls != 1 || len(result.Errors) != 0 || items[0].Rule.ID != "temp" {
				t.Fatalf("unexpected bin calls, errors, or modified input: %d %+v %+v", calls, result, items)
			}
			if cancelAfterBin {
				if !result.Cancelled || !reflect.DeepEqual(order, []string{"bin"}) {
					t.Fatalf("cancellation did not stop remaining cleanup: %+v %v", result, order)
				}
				if _, err := os.Stat(path); err != nil {
					t.Fatalf("cancelled cleanup touched file: %v", err)
				}
			} else {
				if !reflect.DeepEqual(order, []string{"bin", "temp"}) || result.FreedBytes != 12 {
					t.Fatalf("wrong execution order or accounting: %v %+v", order, result)
				}
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("remaining cleanup did not execute: %v", err)
				}
			}
		})
	}
}

func TestConfigSectionAndBuiltinRuleSafety(t *testing.T) {
	t.Parallel()
	cfg := appcfg.DefaultConfig()
	sec := LoadConfig(&cfg)
	if sec.DeleteMode != "recycle" || sec.ArtifactMinDays != 30 {
		t.Fatalf("unexpected cleaner defaults: %+v", sec)
	}
	sec.TotalFreedBytes = 1024 * 1024 * 512
	if err := SaveConfig(&cfg, sec); err != nil {
		t.Fatalf("SaveConfig failed: %v", err)
	}
	if reloaded := LoadConfig(&cfg); reloaded.TotalFreedBytes != sec.TotalFreedBytes {
		t.Fatalf("TotalFreedBytes did not persist: %+v", reloaded)
	}

	rules := BuiltinRules()
	if len(rules) < 15 {
		t.Fatalf("expected comprehensive builtin catalog, got %d", len(rules))
	}
	for _, r := range rules {
		if r.WhatKey == "" || r.WhyKey == "" || r.EffectKey == "" {
			t.Errorf("rule %s missing What/Why/Effect explanation keys", r.ID)
		}
		if r.Tier != winclean.TierSafe && r.DefaultChecked {
			t.Errorf("non-safe rule %s must NEVER be DefaultChecked", r.ID)
		}
	}
}

func TestCleanUserTargetIsolatedPermanentAndAgeGrace(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	oldLog := filepath.Join(dir, "old.log")
	newLog := filepath.Join(dir, "new.log")
	keepTxt := filepath.Join(dir, "keep.txt")

	for _, f := range []string{oldLog, newLog, keepTxt} {
		if err := os.WriteFile(f, []byte("payload-12345"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	oldTime := time.Now().Add(-72 * time.Hour)
	_ = os.Chtimes(oldLog, oldTime, oldTime)
	_ = os.Chtimes(keepTxt, oldTime, oldTime)

	eng := NewEngine(t.TempDir(), nil)
	item := ScannedItem{
		Rule: CleanRule{
			ID:             "test_logs",
			Category:       winclean.CatSystem,
			Kind:           KindDirTree,
			Tier:           winclean.TierSafe,
			OlderThanHours: 24,
			Targets: []TargetDirSpec{{
				AllowedRoot: dir,
				Path:        dir,
				Patterns:    []string{"*.log"},
				Recurse:     false,
				KeepRoot:    true,
			}},
		},
		SizeBytes: 13,
		FileCount: 1,
	}

	res := eng.ExecuteClean(context.Background(), []ScannedItem{item}, "permanent", "", nil)
	if res.DeletedFiles != 1 || res.FreedBytes != 13 {
		t.Fatalf("expected 1 deleted old .log file (13 bytes), got %+v", res)
	}
	if _, err := os.Stat(oldLog); !os.IsNotExist(err) {
		t.Fatalf("old.log should be deleted")
	}
	if _, err := os.Stat(newLog); err != nil {
		t.Fatalf("new.log (<24h) must be preserved")
	}
	if _, err := os.Stat(keepTxt); err != nil {
		t.Fatalf("keep.txt (non-matching pattern) must be preserved")
	}
	if aud := eng.RecentAuditRecords(10); len(aud) != 1 || aud[0].DeletedFiles != 1 {
		t.Fatalf("expected 1 audit record, got %+v", aud)
	}
}

func TestBuiltinRulesNeverTouchGeminiSessions(t *testing.T) {
	t.Parallel()
	rules := BuiltinRules()
	for _, r := range rules {
		for _, tgt := range r.Targets {
			low := filepath.ToSlash(filepath.Clean(tgt.Path))
			if filepath.Base(low) == "tmp" && filepath.Base(filepath.Dir(low)) == ".gemini" {
				t.Fatalf("rule %s must NOT target .gemini/tmp (contains Gemini chats/session-*.json)", r.ID)
			}
		}
	}
}

func TestExecuteCleanHonorsExcludePaths(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	delFile := filepath.Join(dir, "drop.tmp")
	keepFile := filepath.Join(dir, "excluded.tmp")
	for _, f := range []string{delFile, keepFile} {
		if err := os.WriteFile(f, []byte("12345"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	eng := NewEngine(t.TempDir(), nil)
	rule := CleanRule{
		ID:       "test_excl",
		Category: winclean.CatSystem,
		Kind:     KindDirTree,
		Tier:     winclean.TierSafe,
		Targets: []TargetDirSpec{{
			AllowedRoot: dir,
			Path:        dir,
			Recurse:     true,
			KeepRoot:    true,
		}},
	}
	res := eng.ExecuteCleanWithOptions(context.Background(), []ScannedItem{{Rule: rule, SizeBytes: 10, FileCount: 2}}, CleanExecOptions{
		DeleteMode:   "permanent",
		ExcludePaths: []string{keepFile},
	}, nil)
	if res.DeletedFiles != 1 || res.FreedBytes != 5 {
		t.Fatalf("expected 1 deleted file (5 bytes), got %+v", res)
	}
	if _, err := os.Stat(keepFile); err != nil {
		t.Fatalf("excluded file must NOT be deleted during execution: %v", err)
	}
	if _, err := os.Stat(delFile); !os.IsNotExist(err) {
		t.Fatalf("non-excluded file should be deleted")
	}
}

func TestCleanProtectedRootContentsAndDownloads(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("SystemRoot", filepath.Join(home, "Windows"))
	for _, root := range []string{filepath.Join(home, "Windows", "Temp"), filepath.Join(home, "Downloads")} {
		if err := os.MkdirAll(root, 0700); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(root, "old.tmp")
		if err := os.WriteFile(target, []byte("cache"), 0600); err != nil {
			t.Fatal(err)
		}
		if !winclean.IsProtectedRoot(root) || winclean.IsProtectedCleanPath(target) {
			t.Fatal("invalid root-only fixture")
		}
		if _, err := winfs.ValidatePathForMutation(root, target, winclean.IsProtectedCleanPath); err != nil {
			t.Fatalf("eligible recycle target blocked: %v", err)
		}
		stats := cleanUserTarget(context.Background(), TargetDirSpec{AllowedRoot: root, Path: root, Recurse: true, KeepRoot: true}, 0, "permanent", nil)
		if stats.DeletedFiles != 1 {
			t.Fatalf("root children not cleaned: %+v", stats)
		}
		if _, err := os.Stat(root); err != nil {
			t.Fatalf("protected root lost: %v", err)
		}
		if err := winfs.DeleteHandleSafeWithGuard(root, root, true, winclean.IsProtectedCleanPath); err == nil {
			t.Fatal("protected root may not be deleted")
		}
	}
	secret := filepath.Join(home, ".ssh", "secret.key")
	_ = os.MkdirAll(filepath.Dir(secret), 0700)
	_ = os.WriteFile(secret, []byte("keep"), 0600)
	stats := cleanUserTarget(context.Background(), TargetDirSpec{AllowedRoot: filepath.Dir(secret), Path: filepath.Dir(secret), Recurse: true, KeepRoot: true}, 0, "permanent", nil)
	if stats.DeletedFiles != 0 {
		t.Fatalf("protected subtree deleted: %+v", stats)
	}
}

func TestScanAndCleanAllFilesPatternAgree(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "cache_blob"), []byte("cache"), 0600)
	rule := CleanRule{ID: "sample", Kind: KindDirTree, Targets: []TargetDirSpec{{AllowedRoot: dir, Path: dir, Recurse: true, KeepRoot: true, Patterns: []string{"*.*"}}}}
	item := scanSingleRule(context.Background(), rule, nil, buildExcludeChecker(nil))
	res := NewEngine("", nil).ExecuteCleanWithOptions(context.Background(), []ScannedItem{item}, CleanExecOptions{DeleteMode: "permanent"}, nil)
	if item.FileCount != 1 || res.DeletedFiles != 1 {
		t.Fatalf("scan=%d deleted=%d errors=%v", item.FileCount, res.DeletedFiles, res.Errors)
	}
}

func TestDriverCleanupIncludesPartialFailures(t *testing.T) {
	var res CleanResult
	mergeDriverCleanupResults(&res, []windrv.DeleteResult{{PublishedName: "oem1.inf", OK: true}, {PublishedName: "oem2.inf", Error: "in use"}}, map[string]int64{"oem1.inf": 10})
	if res.FreedBytes != 10 || res.DeletedFiles != 1 || len(res.Errors) != 1 {
		t.Fatalf("partial failure lost: %+v", res)
	}
}
