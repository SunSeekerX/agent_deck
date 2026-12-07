package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
)

func TestMCPModalPreviewCacheHitsAndInvalidates(t *testing.T) {
	t.Parallel()
	var cache mcpModalPreviewCache

	rawEnv := "API_TOKEN=secret_token_123456\nNODE_ENV=production"
	if !cache.hasSensitiveKV(0, rawEnv, false) {
		t.Fatal("expected API_TOKEN to be detected as sensitive")
	}
	if cache.maskedValid {
		t.Fatal("expected masked preview to be computed lazily only when requested")
	}
	preview1 := cache.maskedPreview(0, rawEnv, false)
	if !strings.Contains(preview1, "API_TOKEN=") || strings.Contains(preview1, "secret_token_123456") {
		t.Fatalf("expected masked token in preview, got %q", preview1)
	}
	if !cache.maskedValid {
		t.Fatal("expected masked preview cached after computation")
	}

	// Same key must hit cache directly
	preview2 := cache.maskedPreview(0, rawEnv, false)
	if preview2 != preview1 {
		t.Fatalf("expected cached preview %q, got %q", preview1, preview2)
	}

	// Changing raw text invalidates both flags and recomputes
	updatedEnv := "NODE_ENV=staging"
	if cache.hasSensitiveKV(0, updatedEnv, false) {
		t.Fatal("expected NODE_ENV-only env to be non-sensitive")
	}
	if cache.maskedValid {
		t.Fatal("expected raw text change to invalidate masked preview cache")
	}
	preview3 := cache.maskedPreview(0, updatedEnv, false)
	if preview3 != "NODE_ENV=staging" {
		t.Fatalf("unexpected updated preview: %q", preview3)
	}
}

func TestRefreshLocalDiscoverySkipsMCPImportWhenServersExist(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	claudePath := filepath.Join(home, ".claude.json")
	if err := os.WriteFile(claudePath, []byte(`{"mcpServers":{"disk_srv":{"command":"npx","args":["-y","disk"]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	h := newStubMCPSyncHost(false)
	h.envs = []envscan.Environment{{ID: "win", Kind: envscan.KindWindows, HomeDir: home, IsPrimary: true}}
	h.cfg.MCPServers = []appcfg.MCPServerConfig{
		{ID: "existing_srv", Name: "existing_srv", Transport: "stdio", Command: "node"},
	}
	ctrl := NewController()
	if err := ctrl.init(h); err != nil {
		t.Fatal(err)
	}

	ctrl.refreshLocalDiscoveryForEnvsAsync(h.envs)

	if len(ctrl.mcpServers) != 1 || ctrl.mcpServers[0].ID != "existing_srv" {
		t.Fatalf("expected existing mcpServers preserved without re-import, got %+v", ctrl.mcpServers)
	}

	// When mcpServers is empty, automatic discovery still imports from disk
	ctrl.mcpServers = nil
	ctrl.refreshLocalDiscoveryForEnvsAsync(h.envs)
	if len(ctrl.mcpServers) != 1 || ctrl.mcpServers[0].ID != "disk_srv" {
		t.Fatalf("expected empty mcpServers to import from disk, got %+v", ctrl.mcpServers)
	}
}
