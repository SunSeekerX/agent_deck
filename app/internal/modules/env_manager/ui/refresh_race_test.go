package ui

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	envscan "agent_deck/internal/core/env"
	envmgr "agent_deck/internal/modules/env_manager"
)

func TestFastWinEnvRefreshDiscardsStaleResponse(t *testing.T) {
	h := newStubEnvHost(false)
	var uiMu sync.Mutex
	h.onUpdateUI = func(fn func()) {
		uiMu.Lock()
		defer uiMu.Unlock()
		fn()
	}

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	m.selectedEnvID = "windows"
	m.reports["windows"] = envmgr.EnvReport{
		Env: envscan.Environment{ID: "windows", Kind: envscan.KindWindows, Label: "Windows"},
		WinEnv: envmgr.WinEnvState{
			Vars: []envmgr.EnvVarEntry{{Scope: envmgr.ScopeUser, Name: "OLD_VAR", Value: "v0"}},
		},
	}

	call1Started := make(chan struct{})
	releaseCall1 := make(chan struct{})
	call1Done := make(chan struct{})
	call2Done := make(chan struct{})

	var seq atomic.Int32
	origRead := readWinEnvStateFn
	origShadows := scanCommandShadowsFn
	readWinEnvStateFn = func() envmgr.WinEnvState {
		n := seq.Add(1)
		if n == 1 {
			close(call1Started)
			<-releaseCall1
			return envmgr.WinEnvState{
				Vars: []envmgr.EnvVarEntry{{Scope: envmgr.ScopeUser, Name: "DELETED_VAR", Value: "stale"}},
			}
		}
		return envmgr.WinEnvState{
			Vars: []envmgr.EnvVarEntry{{Scope: envmgr.ScopeUser, Name: "NEW_VAR", Value: "fresh"}},
		}
	}
	scanCommandShadowsFn = func(envmgr.WinEnvState) []envmgr.CommandShadow { return nil }
	defer func() {
		readWinEnvStateFn = origRead
		scanCommandShadowsFn = origShadows
	}()

	// 第一次刷新先启动但滞后返回
	m.refreshWinEnvStateFastAsync()
	select {
	case <-call1Started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for first fast refresh")
	}

	// 第二次刷新后启动但先返回
	origHook := h.onUpdateUI
	var applied2 atomic.Bool
	h.onUpdateUI = func(fn func()) {
		origHook(fn)
		if !applied2.Swap(true) {
			close(call2Done)
		} else {
			select {
			case <-call1Done:
			default:
				close(call1Done)
			}
		}
	}
	m.refreshWinEnvStateFastAsync()
	select {
	case <-call2Done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for second fast refresh")
	}

	// 放行更早启动的第一次刷新，确认它被版本守卫丢弃，绝不把旧变量复活
	close(releaseCall1)
	select {
	case <-call1Done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for first refresh callback")
	}

	uiMu.Lock()
	vars := m.reports["windows"].WinEnv.Vars
	uiMu.Unlock()
	if len(vars) != 1 || vars[0].Name != "NEW_VAR" {
		t.Fatalf("stale fast refresh overwrote newer env state: got %+v", vars)
	}
}

func TestScanEnvAsyncPreservesNewerFastWinEnvRefresh(t *testing.T) {
	h := newStubEnvHost(false)
	var uiMu sync.Mutex
	h.onUpdateUI = func(fn func()) {
		uiMu.Lock()
		defer uiMu.Unlock()
		fn()
	}

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	winEnvObj := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, Label: "Windows"}
	m.selectedEnvID = "windows"
	m.reports["windows"] = envmgr.EnvReport{Env: winEnvObj}

	scanStarted := make(chan struct{})
	releaseScan := make(chan struct{})
	fastDone := make(chan struct{})
	scanDone := make(chan struct{})

	origScan := scanEnvWithOptsFn
	origRead := readWinEnvStateFn
	origShadows := scanCommandShadowsFn
	scanEnvWithOptsFn = func(_ context.Context, env envscan.Environment, _ envmgr.ScanOptions) envmgr.EnvReport {
		close(scanStarted)
		<-releaseScan
		return envmgr.EnvReport{
			Env: env,
			Tools: []envmgr.ToolInfo{
				{ID: "go", Installed: true, InPath: true},
			},
			WinEnv: envmgr.WinEnvState{
				Vars: []envmgr.EnvVarEntry{{Scope: envmgr.ScopeUser, Name: "STALE_FULL_SCAN_VAR", Value: "old"}},
			},
		}
	}
	readWinEnvStateFn = func() envmgr.WinEnvState {
		return envmgr.WinEnvState{
			Vars: []envmgr.EnvVarEntry{{Scope: envmgr.ScopeUser, Name: "LATEST_FAST_VAR", Value: "new"}},
		}
	}
	scanCommandShadowsFn = func(envmgr.WinEnvState) []envmgr.CommandShadow { return nil }
	defer func() {
		scanEnvWithOptsFn = origScan
		readWinEnvStateFn = origRead
		scanCommandShadowsFn = origShadows
	}()

	origHook := h.onUpdateUI
	var cbCount atomic.Int32
	h.onUpdateUI = func(fn func()) {
		origHook(fn)
		switch cbCount.Add(1) {
		case 1:
			close(fastDone)
		case 2:
			close(scanDone)
		}
	}

	// 全量扫描先启动
	m.ScanEnvAsync(winEnvObj, false)
	select {
	case <-scanStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for full scan to start")
	}

	// 期间快速刷新完成并写入最新 WinEnv
	m.refreshWinEnvStateFastAsync()
	select {
	case <-fastDone:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for fast refresh to finish")
	}

	// 放行较早启动的全量扫描，验证工具列表更新但最新 WinEnv 不会被旧扫描覆盖
	close(releaseScan)
	select {
	case <-scanDone:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for full scan to finish")
	}

	uiMu.Lock()
	rep := m.reports["windows"]
	uiMu.Unlock()
	if len(rep.WinEnv.Vars) != 1 || rep.WinEnv.Vars[0].Name != "LATEST_FAST_VAR" {
		t.Fatalf("stale ScanEnvAsync overwrote newer fast refresh WinEnv: %+v", rep.WinEnv.Vars)
	}
	if len(rep.Tools) != 1 || rep.Tools[0].ID != "go" {
		t.Fatalf("expected ScanEnvAsync to still update Tools, got %+v", rep.Tools)
	}
}
