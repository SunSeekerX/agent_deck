package registry

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestIDERegistrationAndSharedFileOwnership(t *testing.T) {
	t.Parallel()
	env := providerTestEnv(t)
	shared := env.JoinHome(".cline", "data", "settings", "providers.json")
	settings := env.JoinAppData("Code", "User", "settings.json")
	writeProviderFixture(t, shared, "{}")
	writeProviderFixture(t, settings, "{}")
	writeProviderFixture(t, env.JoinHome(".vscode", "extensions", "extensions.json"), `[{"identifier":{"id":"Sourcegraph.amp"},"relativeLocation":"sourcegraph.amp-1.0.0","version":"1.0.0"},{"identifier":{"id":"rjmacarthy.twinny"},"relativeLocation":"rjmacarthy.twinny-1.0.0"}]`)
	writeProviderFixture(t, env.JoinAppData("Code", "User", "globalStorage", "storage.json"), `{"userDataProfiles":[{"name":"Personal","location":"user1"}]}`)
	writeProviderFixture(t, env.JoinAppData("Code", "User", "profiles", "user1", "extensions.json"), `[{"identifier":{"id":"augment.vscode-augment"},"relativeLocation":"augment.vscode-augment-2.0.0","version":"2.0.0"},{"identifier":{"id":"saoudrizwan.claude-dev"},"relativeLocation":"saoudrizwan.claude-dev-1.0.0"}]`)
	ext := installedExtensions(env, Catalog())
	for _, id := range []string{"amp_ext", "augment", "cline", "twinny"} {
		spec, _ := FindSpec(id)
		ag := discoverAgentWithExtensions(env, spec, nil, nil, nil, "", ext)
		if !ag.Installed {
			t.Errorf("registration missed %s", id)
		}
		for _, item := range ScanAgentCleanupTargets(ag, []DiscoveredAgent{ag}) {
			if !item.SharedWithSibling && (item.Path == settings || item.Path == shared) {
				t.Fatal("unsafe cleanup", item)
			}
		}
		for _, f := range ProfileTargetFiles(ag) {
			if f.AbsPath == settings {
				t.Fatal("IDE settings included in profile switch")
			}
		}
	}
	cliSpec, _ := FindSpec("cline_cli")
	cli := discoverAgentWithExtensions(env, cliSpec, nil, nil, nil, "", ext)
	if cli.Installed {
		t.Fatal("shared file detected as CLI")
	}
	if _, ok := ext["amp"]; ok {
		t.Fatal("extension misidentified as CLI")
	}
	for _, item := range ScanAgentCleanupTargets(cli, []DiscoveredAgent{cli}) {
		if !item.SharedWithSibling && strings.HasPrefix(item.Path, filepath.Join(env.HomeDir, ".cline")) {
			t.Fatal(item)
		}
	}
}

func TestEcosystemInstallAndUninstallMatch(t *testing.T) {
	for _, id := range []string{"codewhale", "junie", "trae_cli"} {
		spec, ok := FindSpec(id)
		if !ok || spec.Install == nil {
			t.Fatal(id)
		}
		us, _ := UninstallSpecForAgent(id)
		for _, m := range spec.Install.Methods {
			if id == "trae_cli" && !strings.Contains(m.Command, "git+https://github.com/bytedance/trae-agent.git") {
				t.Fatal(m.Command)
			}
			if m.ID == "npm" {
				matched := false
				for _, pkg := range us.NPMPackages {
					if m.Command == "npm install -g "+pkg {
						matched = true
					}
				}
				if !matched {
					t.Fatal(m.Command)
				}
			}
		}
	}
}
