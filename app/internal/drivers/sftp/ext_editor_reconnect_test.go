package sftpdrv

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agent_deck/internal/drivers/ssh"
)

func TestExternalEditLargeSameSecondConflict(t *testing.T) {
	const size = 600 << 10
	local := filepath.Join(t.TempDir(), "large.txt")
	if err := os.WriteFile(local, bytes.Repeat([]byte("b"), size), 0600); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Second)
	base := sha256Hex(bytes.Repeat([]byte("a"), size))
	e := &externalEditEntry{
		session:        ExternalEditSession{Active: true, LocalPath: local, RemotePath: "large.txt", RemoteMtime: now},
		lastRemoteHash: base, lastLocalHash: base, lastRemoteSize: size,
		ops: remoteFileOps{
			statInfo: func(context.Context, string) (time.Time, int64, error) { return now, size, nil },
			readFile: func(context.Context, string) ([]byte, time.Time, error) {
				return bytes.Repeat([]byte("c"), size), now, nil
			},
			writeFile: func(context.Context, string, []byte) (time.Time, error) {
				t.Fatal("overwrote a concurrent remote edit")
				return now, nil
			},
		},
	}
	NewExternalEditManager().pollOnce(context.Background(), e)
	if !e.conflictPending {
		t.Fatal("expected pending conflict")
	}
}

func TestExternalEditReconnectRebindsOpsAndProtectsConflicts(t *testing.T) {
	t.Run("reconnect_rebinds_ops_preserves_unsynced_local_edit_and_syncs_via_ops2", func(t *testing.T) {
		var remoteMu sync.Mutex
		remoteContent := []byte("version: 1\n")
		remoteMtime := time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)

		var ops1Closed atomic.Bool
		var ops1CallsAfterRebind atomic.Int32
		var ops2Writes atomic.Int32
		var rebindDone atomic.Bool
		var activeOpsGen atomic.Int32
		activeOpsGen.Store(1)

		makeOps := func(gen int32) remoteFileOps {
			return remoteFileOps{
				resolvePath: func(_ context.Context, rawPath string) (string, error) {
					if gen == 1 && ops1Closed.Load() {
						return "", errors.New("old ssh connection closed")
					}
					return rawPath, nil
				},
				readFile: func(_ context.Context, _ string) ([]byte, time.Time, error) {
					if gen == 1 {
						if rebindDone.Load() {
							ops1CallsAfterRebind.Add(1)
						}
						if ops1Closed.Load() {
							return nil, time.Time{}, errors.New("old ssh connection closed")
						}
					}
					remoteMu.Lock()
					defer remoteMu.Unlock()
					return append([]byte(nil), remoteContent...), remoteMtime, nil
				},
				statMtime: func(_ context.Context, _ string) (time.Time, error) {
					if gen == 1 {
						if rebindDone.Load() {
							ops1CallsAfterRebind.Add(1)
						}
						if ops1Closed.Load() {
							return time.Time{}, errors.New("old ssh connection closed")
						}
					}
					remoteMu.Lock()
					defer remoteMu.Unlock()
					return remoteMtime, nil
				},
				writeFile: func(_ context.Context, _ string, content []byte) (time.Time, error) {
					if gen == 1 {
						if rebindDone.Load() {
							ops1CallsAfterRebind.Add(1)
						}
						if ops1Closed.Load() {
							return time.Time{}, errors.New("old ssh connection closed")
						}
					} else {
						ops2Writes.Add(1)
					}
					remoteMu.Lock()
					defer remoteMu.Unlock()
					remoteContent = append([]byte(nil), content...)
					remoteMtime = remoteMtime.Add(2 * time.Second)
					return remoteMtime, nil
				},
			}
		}

		em := NewExternalEditManager()
		em.baseTempDir = t.TempDir()
		em.pollInterval = 25 * time.Millisecond
		em.launchFn = func(_, _ string) error { return nil }
		em.opsFactory = func(_ *Manager, _ *sshcore.Lease) remoteFileOps {
			return makeOps(activeOpsGen.Load())
		}
		defer em.StopAll()

		syncErrCh := make(chan error, 8)
		syncOKCh := make(chan ExternalEditSession, 8)
		onSync := func(s ExternalEditSession, err error) {
			if err != nil {
				select {
				case syncErrCh <- err:
				default:
				}
				return
			}
			select {
			case syncOKCh <- s:
			default:
			}
		}

		sess1, err := em.OpenForExternalEdit(context.Background(), nil, nil, "host-rebind", "/etc/app/config.yaml", "code", onSync, nil)
		if err != nil {
			t.Fatalf("initial OpenForExternalEdit failed: %v", err)
		}

		// 模拟 SSH 连接断开：关闭 ops1，并在本地产生未同步编辑
		ops1Closed.Store(true)
		const localUnsynced = "version: 2-local-unsynced\n"
		if err := os.WriteFile(sess1.LocalPath, []byte(localUnsynced), 0o600); err != nil {
			t.Fatal(err)
		}

		select {
		case gotErr := <-syncErrCh:
			if gotErr == nil {
				t.Fatal("expected non-nil sync error when ops1 is closed")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for sync error on closed ops1")
		}

		// SSH 重连后切换至 ops2，重开同一主机同一路径
		activeOpsGen.Store(2)
		sess2, err := em.OpenForExternalEdit(context.Background(), nil, nil, "host-rebind", "/etc/app/config.yaml", "code", onSync, nil)
		if err != nil {
			t.Fatalf("rebind OpenForExternalEdit via ops2 failed: %v", err)
		}
		rebindDone.Store(true)

		if sess2.ID != sess1.ID {
			t.Fatalf("expected reused session ID %q, got %q", sess1.ID, sess2.ID)
		}

		// 重开后绝不可静默覆盖本地未同步编辑
		localAfterRebind, err := os.ReadFile(sess2.LocalPath)
		if err != nil || string(localAfterRebind) != localUnsynced {
			t.Fatalf("local unsynced edit was lost on reconnect rebind: got=%q err=%v", string(localAfterRebind), err)
		}

		// 等待后台轮询自动通过新 ops2 将未同步修改写回远端
		select {
		case s := <-syncOKCh:
			if s.SyncCount < 1 {
				t.Fatalf("expected SyncCount >= 1 after ops2 sync, got %+v", s)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for unsynced local edit to sync via ops2")
		}
		remoteMu.Lock()
		gotRemote1 := string(remoteContent)
		remoteMu.Unlock()
		if gotRemote1 != localUnsynced {
			t.Fatalf("remote content after ops2 recovery = %q, want %q", gotRemote1, localUnsynced)
		}

		// 后续继续本地保存，验证通过 ops2 持续成功同步
		const localNext = "version: 3-after-reconnect\n"
		if err := os.WriteFile(sess2.LocalPath, []byte(localNext), 0o600); err != nil {
			t.Fatal(err)
		}
		select {
		case <-syncOKCh:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for subsequent save sync via ops2")
		}
		remoteMu.Lock()
		gotRemote2 := string(remoteContent)
		remoteMu.Unlock()
		if gotRemote2 != localNext {
			t.Fatalf("remote content after subsequent save = %q, want %q", gotRemote2, localNext)
		}
		if ops2Writes.Load() < 2 {
			t.Fatalf("expected at least 2 writes via ops2, got %d", ops2Writes.Load())
		}
		if ops1CallsAfterRebind.Load() != 0 {
			t.Fatalf("old ops1 was still invoked after rebind: calls=%d", ops1CallsAfterRebind.Load())
		}
	})

	t.Run("reconnect_detects_remote_conflict_and_preserves_local_edit", func(t *testing.T) {
		var remoteMu sync.Mutex
		remoteContent := []byte("base-v1")
		remoteMtime := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)

		var ops1Closed atomic.Bool
		var ops2Writes atomic.Int32
		var activeOpsGen atomic.Int32
		activeOpsGen.Store(1)

		makeOps := func(gen int32) remoteFileOps {
			return remoteFileOps{
				resolvePath: func(_ context.Context, rawPath string) (string, error) {
					if gen == 1 && ops1Closed.Load() {
						return "", errors.New("old ssh connection closed")
					}
					return rawPath, nil
				},
				readFile: func(_ context.Context, _ string) ([]byte, time.Time, error) {
					if gen == 1 && ops1Closed.Load() {
						return nil, time.Time{}, errors.New("old ssh connection closed")
					}
					remoteMu.Lock()
					defer remoteMu.Unlock()
					return append([]byte(nil), remoteContent...), remoteMtime, nil
				},
				statMtime: func(_ context.Context, _ string) (time.Time, error) {
					if gen == 1 && ops1Closed.Load() {
						return time.Time{}, errors.New("old ssh connection closed")
					}
					remoteMu.Lock()
					defer remoteMu.Unlock()
					return remoteMtime, nil
				},
				writeFile: func(_ context.Context, _ string, content []byte) (time.Time, error) {
					if gen == 1 && ops1Closed.Load() {
						return time.Time{}, errors.New("old ssh connection closed")
					}
					if gen == 2 {
						ops2Writes.Add(1)
					}
					remoteMu.Lock()
					defer remoteMu.Unlock()
					remoteContent = append([]byte(nil), content...)
					remoteMtime = remoteMtime.Add(5 * time.Second)
					return remoteMtime, nil
				},
			}
		}

		em := NewExternalEditManager()
		em.baseTempDir = t.TempDir()
		em.pollInterval = 25 * time.Millisecond
		em.launchFn = func(_, _ string) error { return nil }
		em.opsFactory = func(_ *Manager, _ *sshcore.Lease) remoteFileOps {
			return makeOps(activeOpsGen.Load())
		}
		defer em.StopAll()

		conflictCh := make(chan ExternalEditConflict, 4)
		syncCh := make(chan ExternalEditSession, 4)

		sess, err := em.OpenForExternalEdit(
			context.Background(),
			nil,
			nil,
			"host-conflict",
			"/srv/app.env",
			"code",
			func(s ExternalEditSession, syncErr error) {
				if syncErr == nil {
					select {
					case syncCh <- s:
					default:
					}
				}
			},
			func(c ExternalEditConflict) {
				select {
				case conflictCh <- c:
				default:
				}
			},
		)
		if err != nil {
			t.Fatalf("OpenForExternalEdit failed: %v", err)
		}

		// 断连期间：本地修改 + 远端也被他人修改
		ops1Closed.Store(true)
		if err := os.WriteFile(sess.LocalPath, []byte("local-unsynced-edit"), 0o600); err != nil {
			t.Fatal(err)
		}
		remoteMu.Lock()
		remoteContent = []byte("remote-concurrent-edit")
		remoteMtime = remoteMtime.Add(30 * time.Second)
		wantActualMtime := remoteMtime
		remoteMu.Unlock()

		// 使用新 ops2 重开：必须检测冲突、回调 onConflict、保留本地修改、绝不盲写远端
		activeOpsGen.Store(2)
		reused, err := em.OpenForExternalEdit(context.Background(), nil, nil, "host-conflict", "/srv/app.env", "code", nil, nil)
		if err != nil {
			t.Fatalf("rebind OpenForExternalEdit failed: %v", err)
		}
		if reused.ID != sess.ID {
			t.Fatalf("expected same session ID %q, got %q", sess.ID, reused.ID)
		}

		select {
		case c := <-conflictCh:
			if c.SessionID != sess.ID || !c.ActualMtime.Equal(wantActualMtime) {
				t.Fatalf("unexpected conflict payload: %+v", c)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for reconnect conflict callback")
		}

		// 等待几轮轮询，确认冲突保护持续拦截自动覆写
		time.Sleep(80 * time.Millisecond)
		if ops2Writes.Load() != 0 {
			t.Fatalf("conflict protection failed: ops2 wrote %d times before user decision", ops2Writes.Load())
		}
		localGot, err := os.ReadFile(sess.LocalPath)
		if err != nil || string(localGot) != "local-unsynced-edit" {
			t.Fatalf("local unsynced edit overwritten on conflict: got=%q err=%v", string(localGot), err)
		}
		remoteMu.Lock()
		remoteGot := string(remoteContent)
		remoteMu.Unlock()
		if remoteGot != "remote-concurrent-edit" {
			t.Fatalf("remote content overwritten on conflict: got=%q", remoteGot)
		}

		// 用户决定强制推送时，必须直接通过已替换的新 ops2 成功写回远端
		if err := em.ForcePushSession(context.Background(), sess.ID); err != nil {
			t.Fatalf("ForcePushSession via rebound ops2 failed: %v", err)
		}
		select {
		case <-syncCh:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for ForcePushSession callback")
		}
		remoteMu.Lock()
		finalRemote := string(remoteContent)
		remoteMu.Unlock()
		if finalRemote != "local-unsynced-edit" || ops2Writes.Load() != 1 {
			t.Fatalf("ForcePushSession did not write via ops2: remote=%q writes=%d", finalRemote, ops2Writes.Load())
		}
	})

	t.Run("reconnect_detects_same_second_remote_hash_conflict", func(t *testing.T) {
		var remoteMu sync.Mutex
		remoteContent := []byte("same-sec-v1")
		fixedMtime := time.Date(2026, 8, 1, 14, 0, 0, 0, time.UTC)

		var activeOpsGen atomic.Int32
		activeOpsGen.Store(1)

		em := NewExternalEditManager()
		em.baseTempDir = t.TempDir()
		em.pollInterval = 1 * time.Hour
		em.launchFn = func(_, _ string) error { return nil }
		em.opsFactory = func(_ *Manager, _ *sshcore.Lease) remoteFileOps {
			return remoteFileOps{
				resolvePath: func(_ context.Context, p string) (string, error) { return p, nil },
				readFile: func(_ context.Context, _ string) ([]byte, time.Time, error) {
					remoteMu.Lock()
					defer remoteMu.Unlock()
					return append([]byte(nil), remoteContent...), fixedMtime, nil
				},
				statMtime: func(_ context.Context, _ string) (time.Time, error) {
					return fixedMtime, nil
				},
				writeFile: func(_ context.Context, _ string, content []byte) (time.Time, error) {
					remoteMu.Lock()
					defer remoteMu.Unlock()
					remoteContent = append([]byte(nil), content...)
					return fixedMtime, nil
				},
			}
		}
		defer em.StopAll()

		conflictCh := make(chan ExternalEditConflict, 2)
		sess, err := em.OpenForExternalEdit(context.Background(), nil, nil, "host-hash", "/srv/same_sec.txt", "code", nil, func(c ExternalEditConflict) {
			conflictCh <- c
		})
		if err != nil {
			t.Fatal(err)
		}

		// 同秒内远端内容发生变化（mtime 未变），同时本地也有未同步编辑
		if err := os.WriteFile(sess.LocalPath, []byte("local-edit-same-sec"), 0o600); err != nil {
			t.Fatal(err)
		}
		remoteMu.Lock()
		remoteContent = []byte("remote-edit-same-sec-diff-len")
		remoteMu.Unlock()

		activeOpsGen.Store(2)
		if _, err := em.OpenForExternalEdit(context.Background(), nil, nil, "host-hash", "/srv/same_sec.txt", "code", nil, nil); err != nil {
			t.Fatal(err)
		}

		select {
		case c := <-conflictCh:
			if c.SessionID != sess.ID {
				t.Fatalf("unexpected conflict session: %+v", c)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("expected conflict detected via remote hash/size check even when mtime unchanged")
		}
		localGot, err := os.ReadFile(sess.LocalPath)
		if err != nil || string(localGot) != "local-edit-same-sec" {
			t.Fatalf("local edit overwritten: got=%q err=%v", string(localGot), err)
		}
	})

	t.Run("end_to_end_real_sftp_lease_reconnect", func(t *testing.T) {
		remoteHome := t.TempDir()
		remoteFile := filepath.Join(remoteHome, "service.conf")
		if err := os.WriteFile(remoteFile, []byte("port=8080\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		host, port, stopSrv := startTestSFTPServer(t, remoteHome, "rebindpass")
		defer stopSrv()

		store, err := sshcore.OpenStore(":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = store.Close() }()

		prof, err := store.SaveHost(sshcore.HostProfile{
			Name:     "rebind-live-host",
			Host:     host,
			Port:     port,
			User:     "tester",
			AuthType: sshcore.AuthPassword,
			Password: "rebindpass",
		})
		if err != nil {
			t.Fatal(err)
		}

		pool := sshcore.NewPool(store)
		defer pool.CloseAll()

		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		lease1, err := pool.Acquire(ctx, prof)
		if err != nil {
			t.Fatalf("Acquire lease1 failed: %v", err)
		}

		mgr := NewManager()
		defer mgr.CloseAll()

		em := NewExternalEditManager()
		em.baseTempDir = t.TempDir()
		em.pollInterval = 25 * time.Millisecond
		em.launchFn = func(_, _ string) error { return nil }
		defer em.StopAll()

		errCh := make(chan error, 4)
		okCh := make(chan ExternalEditSession, 4)
		onSync := func(s ExternalEditSession, syncErr error) {
			if syncErr != nil {
				select {
				case errCh <- syncErr:
				default:
				}
				return
			}
			select {
			case okCh <- s:
			default:
			}
		}

		sess1, err := em.OpenForExternalEdit(ctx, mgr, lease1, prof.ID, "~/service.conf", "code", onSync, nil)
		if err != nil {
			t.Fatalf("OpenForExternalEdit with lease1 failed: %v", err)
		}

		// 关闭旧 lease1 并修改本地文件，确认旧连接报错
		pool.Release(prof.ID, true)
		if !lease1.IsClosed() {
			t.Fatal("expected lease1 closed after Release(force=true)")
		}
		if err := os.WriteFile(sess1.LocalPath, []byte("port=9090\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		select {
		case <-errCh:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for closed-lease sync error")
		}

		// 建立新 lease2 并重开同一路径：保留本地修改并通过 lease2 成功回写远端文件
		lease2, err := pool.Acquire(ctx, prof)
		if err != nil {
			t.Fatalf("Acquire lease2 failed: %v", err)
		}
		sess2, err := em.OpenForExternalEdit(ctx, mgr, lease2, prof.ID, "~/service.conf", "code", onSync, nil)
		if err != nil {
			t.Fatalf("OpenForExternalEdit with lease2 failed: %v", err)
		}
		if sess2.ID != sess1.ID {
			t.Fatalf("expected same session reused across lease reconnect: %q vs %q", sess1.ID, sess2.ID)
		}

		select {
		case <-okCh:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for sync over reconnected lease2")
		}

		gotRemote, err := os.ReadFile(remoteFile)
		if err != nil || string(gotRemote) != "port=9090\n" {
			t.Fatalf("expected remote file synced over lease2: got=%q err=%v", string(gotRemote), err)
		}
	})

	t.Run("unresolved_rebind_conflict_blocks_subsequent_local_edits_until_explicit_resolution", func(t *testing.T) {
		em := NewExternalEditManager()
		local := filepath.Join(t.TempDir(), "sample.txt")
		writeLocal := func(s string) {
			t.Helper()
			if err := os.WriteFile(local, []byte(s), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		writeLocal("local1")
		now := time.Now().Truncate(time.Second)
		baseHash := sha256Hex([]byte("base"))

		var remoteMu sync.Mutex
		remote := "other"
		var writes atomic.Int32

		e := &externalEditEntry{
			session: ExternalEditSession{
				ID:          "ext-sticky-1",
				Active:      true,
				RemoteMtime: now,
				LocalPath:   local,
				RemotePath:  "sample.txt",
			},
			lastRemoteHash: baseHash,
			lastLocalHash:  baseHash,
			lastRemoteSize: 4,
			stopCh:         make(chan struct{}),
			doneCh:         make(chan struct{}),
		}
		em.mu.Lock()
		em.sessions[e.session.ID] = e
		em.mu.Unlock()

		ops := remoteFileOps{
			statMtime: func(context.Context, string) (time.Time, error) { return now, nil },
			readFile: func(context.Context, string) ([]byte, time.Time, error) {
				remoteMu.Lock()
				defer remoteMu.Unlock()
				return []byte(remote), now, nil
			},
			writeFile: func(_ context.Context, _ string, data []byte) (time.Time, error) {
				writes.Add(1)
				remoteMu.Lock()
				defer remoteMu.Unlock()
				remote = string(data)
				return now, nil
			},
		}

		snap, _, conflict, reused, err := em.rebindExistingSession(context.Background(), e, ops, "sample.txt", "", nil, nil)
		if err != nil || !reused || conflict == nil {
			t.Fatalf("expected rebind conflict: reused=%v conflict=%+v err=%v", reused, conflict, err)
		}
		if !snap.ConflictPending {
			t.Fatalf("expected ConflictPending=true on session snapshot after rebind conflict, got %+v", snap)
		}

		// Subsequent local edits with unchanged remote mtime must NEVER bypass the conflict lock.
		writeLocal("local2")
		em.pollOnce(context.Background(), e)
		em.pollOnce(context.Background(), e)
		writeLocal("local3")
		em.pollOnce(context.Background(), e)

		remoteMu.Lock()
		gotRemote := remote
		remoteMu.Unlock()
		if gotRemote != "other" || writes.Load() != 0 {
			t.Fatalf("unresolved conflict bypassed by pollOnce: remote=%q writes=%d", gotRemote, writes.Load())
		}
		if list := em.ListSessions(); len(list) != 1 || !list[0].ConflictPending {
			t.Fatalf("expected ConflictPending=true to remain latched, got %+v", list)
		}

		// Explicit ForcePushSession resolves the conflict, writes local3, and unlocks auto-sync.
		if err := em.ForcePushSession(context.Background(), e.session.ID); err != nil {
			t.Fatalf("ForcePushSession failed: %v", err)
		}
		remoteMu.Lock()
		gotAfterForce := remote
		remoteMu.Unlock()
		if gotAfterForce != "local3" || writes.Load() != 1 {
			t.Fatalf("expected ForcePushSession to write local3 once, got remote=%q writes=%d", gotAfterForce, writes.Load())
		}
		if list := em.ListSessions(); len(list) != 1 || list[0].ConflictPending {
			t.Fatalf("expected ConflictPending cleared after ForcePushSession, got %+v", list)
		}

		// After explicit resolution, further local edits resume normal auto-sync.
		writeLocal("local4")
		em.pollOnce(context.Background(), e)
		remoteMu.Lock()
		gotAfterNext := remote
		remoteMu.Unlock()
		if gotAfterNext != "local4" || writes.Load() != 2 {
			t.Fatalf("expected normal auto-sync after conflict resolution, got remote=%q writes=%d", gotAfterNext, writes.Load())
		}
	})

	t.Run("same_second_poll_conflict_locks_until_pull_remote", func(t *testing.T) {
		var remoteMu sync.Mutex
		remoteContent := []byte("base")
		fixedMtime := time.Date(2026, 8, 2, 9, 0, 0, 0, time.UTC)
		var writes atomic.Int32

		em := NewExternalEditManager()
		em.baseTempDir = t.TempDir()
		em.pollInterval = time.Hour
		em.launchFn = func(_, _ string) error { return nil }
		em.opsFactory = func(_ *Manager, _ *sshcore.Lease) remoteFileOps {
			return remoteFileOps{
				resolvePath: func(_ context.Context, p string) (string, error) { return p, nil },
				statMtime: func(_ context.Context, _ string) (time.Time, error) {
					return fixedMtime, nil
				},
				readFile: func(_ context.Context, _ string) ([]byte, time.Time, error) {
					remoteMu.Lock()
					defer remoteMu.Unlock()
					return append([]byte(nil), remoteContent...), fixedMtime, nil
				},
				writeFile: func(_ context.Context, _ string, data []byte) (time.Time, error) {
					writes.Add(1)
					remoteMu.Lock()
					defer remoteMu.Unlock()
					remoteContent = append([]byte(nil), data...)
					return fixedMtime, nil
				},
			}
		}
		defer em.StopAll()

		conflictCh := make(chan ExternalEditConflict, 4)
		sess, err := em.OpenForExternalEdit(context.Background(), nil, nil, "host-poll-lock", "/srv/conf.ini", "code", nil, func(c ExternalEditConflict) {
			conflictCh <- c
		})
		if err != nil {
			t.Fatal(err)
		}
		entry, ok := em.getEntry(sess.ID)
		if !ok {
			t.Fatal("missing entry")
		}

		// Remote modified in the same second (same mtime & same byte length), local also edited.
		remoteMu.Lock()
		remoteContent = []byte("diff")
		remoteMu.Unlock()
		if err := os.WriteFile(sess.LocalPath, []byte("loc1"), 0o600); err != nil {
			t.Fatal(err)
		}
		em.pollOnce(context.Background(), entry)

		select {
		case <-conflictCh:
		case <-time.After(time.Second):
			t.Fatal("expected same-second pollOnce conflict callback")
		}

		// Editing local again must still be blocked while conflict is pending.
		if err := os.WriteFile(sess.LocalPath, []byte("loc2-more-edits"), 0o600); err != nil {
			t.Fatal(err)
		}
		em.pollOnce(context.Background(), entry)
		em.pollOnce(context.Background(), entry)
		remoteMu.Lock()
		gotRemote := string(remoteContent)
		remoteMu.Unlock()
		if gotRemote != "diff" || writes.Load() != 0 {
			t.Fatalf("same-second conflict failed to block pollOnce overwrite: remote=%q writes=%d", gotRemote, writes.Load())
		}

		// Explicit PullRemoteSession updates local copy and clears conflict lock.
		if err := em.PullRemoteSession(context.Background(), sess.ID); err != nil {
			t.Fatalf("PullRemoteSession failed: %v", err)
		}
		gotLocal, err := os.ReadFile(sess.LocalPath)
		if err != nil || string(gotLocal) != "diff" {
			t.Fatalf("expected local file updated by PullRemoteSession, got=%q err=%v", string(gotLocal), err)
		}
		if list := em.ListSessions(); len(list) != 1 || list[0].ConflictPending {
			t.Fatalf("expected ConflictPending cleared after PullRemoteSession, got %+v", list)
		}

		// Subsequent local edit auto-syncs cleanly.
		if err := os.WriteFile(sess.LocalPath, []byte("after-pull"), 0o600); err != nil {
			t.Fatal(err)
		}
		em.pollOnce(context.Background(), entry)
		remoteMu.Lock()
		gotFinal := string(remoteContent)
		remoteMu.Unlock()
		if gotFinal != "after-pull" || writes.Load() != 1 {
			t.Fatalf("expected auto-sync after PullRemoteSession, got remote=%q writes=%d", gotFinal, writes.Load())
		}
	})
}
