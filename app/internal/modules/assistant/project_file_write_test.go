package assistant

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"agent_deck/internal/drivers/protocols/inference"
	"agent_deck/internal/drivers/protocols/ir"
)

func TestProjectFileWritePreservesExistingBakAndNoSidecarBak(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	work := t.TempDir()

	existingTarget := filepath.Join(work, "config.yaml")
	existingBak := existingTarget + ".bak"
	newTarget := filepath.Join(work, "brand_new.txt")
	newBak := newTarget + ".bak"
	multiTarget := filepath.Join(work, "multi.go")
	multiBak := multiTarget + ".bak"
	cleanTarget := filepath.Join(work, "no_bak_file.txt")

	const (
		preciousExistingBak = "USER_PRECIOUS_CONFIG_BACKUP_v1\x00\xff\n"
		preciousNewBak      = "USER_PRECIOUS_NEW_BACKUP_v2\n"
		preciousMultiBak    = "USER_PRECIOUS_MULTI_BACKUP_v3\n"
	)

	createFile(t, existingTarget, "mode: old\n")
	if err := os.WriteFile(existingBak, []byte(preciousExistingBak), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newBak, []byte(preciousNewBak), 0600); err != nil {
		t.Fatal(err)
	}
	createFile(t, multiTarget, "a := 1\nb := 2\n")
	if err := os.WriteFile(multiBak, []byte(preciousMultiBak), 0600); err != nil {
		t.Fatal(err)
	}
	createFile(t, cleanTarget, "clean v0\n")

	var callNum atomic.Int32
	rt := NewRuntime()
	rt.SetSources([]Source{{
		ID:    "m",
		Label: "Model",
		RunTurn: func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error) {
			switch callNum.Add(1) {
			case 1:
				return inference.TurnResponse{
					Blocks: []ir.ContentBlock{
						{Kind: ir.BlockToolUse, ToolCallID: "w_new", ToolName: "write_file", ToolInput: map[string]any{"path": "brand_new.txt", "content": "fresh content\n"}},
						{Kind: ir.BlockToolUse, ToolCallID: "w_over", ToolName: "write_file", ToolInput: map[string]any{"path": "no_bak_file.txt", "content": "clean v1\n"}},
						{Kind: ir.BlockToolUse, ToolCallID: "e_cfg", ToolName: "edit_file", ToolInput: map[string]any{"path": "config.yaml", "target": "mode: old", "replacement": "mode: new"}},
						{Kind: ir.BlockToolUse, ToolCallID: "m_go", ToolName: "multi_edit", ToolInput: map[string]any{
							"path": "multi.go",
							"edits": []any{
								map[string]any{"target": "a := 1", "replacement": "a := 10"},
								map[string]any{"target": "b := 2", "replacement": "b := 20"},
							},
						}},
					},
					StopReason: "tool_use",
				}, nil
			default:
				return inference.TurnResponse{
					Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "all writes complete"}},
					StopReason: "end_turn",
				}, nil
			}
		},
	}})

	b := newChats(t, dir, rt)
	id, err := b.Send("", "", Request{Engine: "m", Instruction: "edit project files", WorkDir: work, PermissionMode: PermAuto}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := awaitChat(t, b, id, 1, Done)
	for i, st := range c.Last().Reply.Steps {
		if st.Status != StepDone {
			t.Fatalf("step %d (%s) failed: %+v", i, st.ToolName, st)
		}
	}

	// Verify target files got updated cleanly.
	if raw, _ := os.ReadFile(newTarget); string(raw) != "fresh content\n" {
		t.Fatalf("brand_new.txt content = %q", string(raw))
	}
	if raw, _ := os.ReadFile(cleanTarget); string(raw) != "clean v1\n" {
		t.Fatalf("no_bak_file.txt content = %q", string(raw))
	}
	if raw, _ := os.ReadFile(existingTarget); string(raw) != "mode: new\n" {
		t.Fatalf("config.yaml content = %q", string(raw))
	}
	if raw, _ := os.ReadFile(multiTarget); string(raw) != "a := 10\nb := 20\n" {
		t.Fatalf("multi.go content = %q", string(raw))
	}

	// Pre-existing user .bak files MUST remain 100% untouched byte-for-byte!
	if raw, err := os.ReadFile(existingBak); err != nil || string(raw) != preciousExistingBak {
		t.Fatalf("existing config.yaml.bak was clobbered! err=%v got=%q", err, string(raw))
	}
	if raw, err := os.ReadFile(newBak); err != nil || string(raw) != preciousNewBak {
		t.Fatalf("existing brand_new.txt.bak was clobbered! err=%v got=%q", err, string(raw))
	}
	if raw, err := os.ReadFile(multiBak); err != nil || string(raw) != preciousMultiBak {
		t.Fatalf("existing multi.go.bak was clobbered! err=%v got=%q", err, string(raw))
	}

	// Files without a pre-existing .bak MUST NOT gain any sidecar .bak or temp files!
	if _, err := os.Stat(cleanTarget + ".bak"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected sidecar .bak file created for no_bak_file.txt: err=%v", err)
	}
	entries, err := os.ReadDir(work)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp") {
			t.Fatalf("leftover temp file in project directory: %s", e.Name())
		}
	}
}

func TestProjectFileWriteAndRemoveCheckedConcurrencyAndConflicts(t *testing.T) {
	t.Parallel()
	work := t.TempDir()

	// 1. Brand-new creation: concurrent O_EXCL/CREATE_NEW race -> exactly 1 winner, all others ErrConflict.
	raceNew := filepath.Join(work, "race_new.txt")
	const workers = 16
	var newWins atomic.Int32
	var newConflicts atomic.Int32
	var winnerBody atomic.Value
	startNew := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			<-startNew
			body := fmt.Sprintf("creator-%02d\n", id)
			err := writeProjectFileChecked(raceNew, []byte(body), 0600, false, "")
			if err == nil {
				newWins.Add(1)
				winnerBody.Store(body)
			} else if errors.Is(err, ErrConflict) {
				newConflicts.Add(1)
			} else {
				t.Errorf("worker %d unexpected create error: %v", id, err)
			}
		}(i)
	}
	close(startNew)
	wg.Wait()
	if newWins.Load() != 1 || newConflicts.Load() != workers-1 {
		t.Fatalf("create race: wins=%d conflicts=%d, want 1 / %d", newWins.Load(), newConflicts.Load(), workers-1)
	}
	gotNew, err := os.ReadFile(raceNew)
	if err != nil || string(gotNew) != winnerBody.Load().(string) {
		t.Fatalf("create race file corrupted: err=%v got=%q want=%q", err, string(gotNew), winnerBody.Load())
	}

	// 2. Concurrent CAS update stress test: N goroutines all expect initialSHA -> exactly 1 succeeds, N-1 get ErrConflict!
	raceEdit := filepath.Join(work, "race_edit.txt")
	initialBytes := []byte("initial-base-v0-longer-content-for-truncation-check\n")
	if err := os.WriteFile(raceEdit, initialBytes, 0600); err != nil {
		t.Fatal(err)
	}
	initialSHA := sha256Bytes(initialBytes)

	var editWins atomic.Int32
	var editConflicts atomic.Int32
	var editWinnerBody atomic.Value
	startEdit := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			<-startEdit
			body := fmt.Sprintf("winner-%02d\n", id) // deliberately shorter than initialBytes to verify SetEndOfFile/Truncate!
			err := writeProjectFileChecked(raceEdit, []byte(body), 0600, true, initialSHA)
			if err == nil {
				editWins.Add(1)
				editWinnerBody.Store(body)
			} else if errors.Is(err, ErrConflict) {
				editConflicts.Add(1)
			} else {
				t.Errorf("worker %d unexpected update error: %v", id, err)
			}
		}(i)
	}
	close(startEdit)
	wg.Wait()
	if editWins.Load() != 1 || editConflicts.Load() != workers-1 {
		t.Fatalf("update race: wins=%d conflicts=%d, want 1 / %d", editWins.Load(), editConflicts.Load(), workers-1)
	}
	gotEdit, err := os.ReadFile(raceEdit)
	if err != nil || string(gotEdit) != editWinnerBody.Load().(string) {
		t.Fatalf("update race file mismatch (possible missing truncate or clobber): err=%v got=%q want=%q", err, string(gotEdit), editWinnerBody.Load())
	}

	// 3. removeProjectFileChecked refuses removal on hash mismatch, succeeds on exact hash match,
	//    and racing writer vs remover NEVER deletes newer data written by the writer!
	raceDel := filepath.Join(work, "race_del.txt")
	for round := 0; round < 10; round++ {
		v0 := []byte(fmt.Sprintf("round-%d-v0\n", round))
		v1 := []byte(fmt.Sprintf("round-%d-v1-newer\n", round))
		if err := os.WriteFile(raceDel, v0, 0600); err != nil {
			t.Fatal(err)
		}
		v0SHA := sha256Bytes(v0)

		var writeErr, removeErr error
		goCh := make(chan struct{})
		var rwg sync.WaitGroup
		rwg.Add(2)
		go func() {
			defer rwg.Done()
			<-goCh
			writeErr = writeProjectFileChecked(raceDel, v1, 0600, true, v0SHA)
		}()
		go func() {
			defer rwg.Done()
			<-goCh
			removeErr = removeProjectFileChecked(raceDel, v0SHA)
		}()
		close(goCh)
		rwg.Wait()

		switch {
		case writeErr == nil && errors.Is(removeErr, ErrConflict):
			// Writer won -> file MUST still exist with exact v1 bytes!
			disk, rerr := os.ReadFile(raceDel)
			if rerr != nil || string(disk) != string(v1) {
				t.Fatalf("round %d: writer won but file lost/corrupted: err=%v got=%q", round, rerr, string(disk))
			}
		case removeErr == nil && errors.Is(writeErr, ErrConflict):
			// Remover won -> file MUST be gone!
			if _, serr := os.Stat(raceDel); !errors.Is(serr, os.ErrNotExist) {
				t.Fatalf("round %d: remover won but file still exists: err=%v", round, serr)
			}
		default:
			t.Fatalf("round %d: invalid concurrent outcome: writeErr=%v removeErr=%v", round, writeErr, removeErr)
		}
		_ = os.Remove(raceDel)
	}

	// 4. Stale hash on removeProjectFileChecked always returns ErrConflict and leaves file intact.
	protected := filepath.Join(work, "keep.txt")
	if err := os.WriteFile(protected, []byte("newer user content"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := removeProjectFileChecked(protected, sha256Bytes([]byte("old agent content"))); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict for stale remove hash, got %v", err)
	}
	if raw, err := os.ReadFile(protected); err != nil || string(raw) != "newer user content" {
		t.Fatalf("protected file altered after failed remove: err=%v raw=%q", err, string(raw))
	}
	// Exact hash removes cleanly.
	if err := removeProjectFileChecked(protected, sha256Bytes([]byte("newer user content"))); err != nil {
		t.Fatalf("exact-hash removeProjectFileChecked failed: %v", err)
	}
	if _, err := os.Stat(protected); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected file removed, err=%v", err)
	}
}

func TestProjectFileWriteRefusesSymlinkAndExternalWriteLockConflict(t *testing.T) {
	t.Parallel()
	work := t.TempDir()

	// 1. Directory target is rejected with ErrScope.
	subDir := filepath.Join(work, "subdir")
	if err := os.MkdirAll(subDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := writeProjectFileChecked(subDir, []byte("x"), 0600, true, ""); !errors.Is(err, ErrScope) {
		t.Fatalf("expected ErrScope for directory target, got %v", err)
	}

	// 2. On Windows, an external process/handle holding GENERIC_WRITE causes writeProjectFileChecked
	//    and removeProjectFileChecked to fail cleanly with ErrConflict (ERROR_SHARING_VIOLATION)!
	if runtime.GOOS == "windows" {
		locked := filepath.Join(work, "externally_open.txt")
		orig := []byte("open by external editor\n")
		if err := os.WriteFile(locked, orig, 0600); err != nil {
			t.Fatal(err)
		}
		extFile, err := os.OpenFile(locked, os.O_RDWR, 0600)
		if err != nil {
			t.Fatal(err)
		}
		defer extFile.Close()

		sha := sha256Bytes(orig)
		if werr := writeProjectFileChecked(locked, []byte("clobber"), 0600, true, sha); !errors.Is(werr, ErrConflict) {
			t.Fatalf("expected ErrConflict when external handle holds write access on Windows, got %v", werr)
		}
		if rerr := removeProjectFileChecked(locked, sha); !errors.Is(rerr, ErrConflict) {
			t.Fatalf("expected ErrConflict on remove when external handle holds write access on Windows, got %v", rerr)
		}
	}

	// 3. Symlink target is refused with ErrScope (when OS permits symlink creation in test env).
	realFile := filepath.Join(work, "real.txt")
	linkFile := filepath.Join(work, "link.txt")
	if err := os.WriteFile(realFile, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realFile, linkFile); err == nil {
		if werr := writeProjectFileChecked(linkFile, []byte("pwned"), 0600, true, sha256Bytes([]byte("secret"))); !errors.Is(werr, ErrScope) {
			t.Fatalf("expected ErrScope for symlink write, got %v", werr)
		}
		if rerr := removeProjectFileChecked(linkFile, sha256Bytes([]byte("secret"))); !errors.Is(rerr, ErrScope) {
			t.Fatalf("expected ErrScope for symlink remove, got %v", rerr)
		}
		if raw, _ := os.ReadFile(realFile); string(raw) != "secret" {
			t.Fatalf("symlink target was modified: %q", string(raw))
		}
	}
}

type faultingProjectFile struct {
	*os.File
	fail      string
	permanent bool
}

func (f *faultingProjectFile) fault(at string) bool {
	if f.fail != at {
		return false
	}
	if !f.permanent {
		f.fail = ""
	}
	return true
}
func (f *faultingProjectFile) Write(p []byte) (int, error) {
	if f.fault("write") {
		n, _ := f.File.Write(p[:len(p)/2])
		return n, os.ErrPermission
	}
	return f.File.Write(p)
}
func (f *faultingProjectFile) Sync() error {
	if f.fault("sync") {
		return os.ErrPermission
	}
	return f.File.Sync()
}
func (f *faultingProjectFile) Truncate(n int64) error {
	if f.fault("truncate") {
		return os.ErrPermission
	}
	return f.File.Truncate(n)
}

func TestProjectFileWriteRollbackAndRecovery(t *testing.T) {
	t.Parallel()
	for _, fault := range []string{"write", "truncate", "sync", "unrestorable"} {
		t.Run(fault, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "target")
			old := []byte("original data for rollback")
			if err := os.WriteFile(path, old, 0600); err != nil {
				t.Fatal(err)
			}
			bak, _, err := createUndoBackup(dir, path)
			if err != nil {
				t.Fatal(err)
			}
			f, err := os.OpenFile(path, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			broken := &faultingProjectFile{File: f, fail: fault}
			if fault == "unrestorable" {
				broken.fail = "sync"
				broken.permanent = true
			}
			err = commitLockedProjectFile(broken, []byte("partial"), sha256Bytes(old))
			if cerr := f.Close(); cerr != nil {
				t.Fatal(cerr)
			}
			if !errors.Is(err, os.ErrPermission) {
				t.Fatalf("missing failure: %v", err)
			}
			st := AgentStep{Status: StepError}
			_ = recordWriteFailure(&st, path, bak, sha256Bytes(old), err)
			if fault == "unrestorable" {
				if !st.CanUndo() {
					t.Fatal("missing recovery record")
				}
				if b, e := os.ReadFile(bak); e != nil || string(b) != string(old) {
					t.Fatalf("lost undo copy: %v", e)
				}
				if _, e := revertStepFiles(context.Background(), st, dir); e != nil {
					t.Fatal(e)
				}
			}
			if b, e := os.ReadFile(path); e != nil || string(b) != string(old) {
				t.Fatalf("lost original: %q, %v", b, e)
			}
		})
	}
}
func TestProjectFileWriteRejectsHardLinks(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	f, link := filepath.Join(root, "one"), filepath.Join(root, "two")
	if err := os.WriteFile(f, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(f, link); err != nil {
		t.Fatal(err)
	}
	if err := writeProjectFileChecked(f, []byte("new"), 0600, true, sha256Bytes([]byte("old"))); !errors.Is(err, ErrScope) {
		t.Fatal(err)
	}
	for _, p := range []string{f, link} {
		if b, e := os.ReadFile(p); e != nil || string(b) != "old" {
			t.Fatalf("alias %s modified: %q, %v", p, b, e)
		}
	}
}
