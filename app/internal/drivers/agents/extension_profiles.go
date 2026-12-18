package registry

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/i18n"
)

type ideHostSpec struct {
	id          string
	label       string
	extDirRel   string
	userDataRel string
	cliNames    []string
	desktopID   string
	binRelPath  string
}

var desktopIDEHosts = []ideHostSpec{
	{id: "vscode", label: "VS Code", extDirRel: ".vscode/extensions", userDataRel: "Code", cliNames: []string{"code.cmd", "code"}, desktopID: "host_vscode", binRelPath: `bin\code.cmd`},
	{id: "vscode_insiders", label: "VS Code Insiders", extDirRel: ".vscode-insiders/extensions", userDataRel: "Code - Insiders", cliNames: []string{"code-insiders.cmd", "code-insiders"}, desktopID: "host_vscode_insiders", binRelPath: `bin\code-insiders.cmd`},
	{id: "cursor", label: "Cursor IDE", extDirRel: ".cursor/extensions", userDataRel: "Cursor", cliNames: []string{"cursor.cmd", "cursor"}, desktopID: "cursor", binRelPath: `resources\app\bin\cursor.cmd`},
	{id: "windsurf", label: "Windsurf", extDirRel: ".windsurf/extensions", userDataRel: "Windsurf", cliNames: []string{"windsurf.cmd", "windsurf"}, desktopID: "windsurf", binRelPath: `bin\windsurf.cmd`},
	{id: "kiro", label: "Kiro IDE", extDirRel: ".kiro/extensions", userDataRel: "Kiro", cliNames: []string{"kiro.cmd", "kiro"}, desktopID: "kiro", binRelPath: `bin\kiro.cmd`},
	{id: "antigravity", label: "Antigravity IDE", extDirRel: ".antigravity/extensions", userDataRel: "Antigravity", cliNames: []string{"antigravity.cmd", "antigravity"}, desktopID: "antigravity", binRelPath: `bin\antigravity.cmd`},
}

// Each host manifest is read only once per discovery, including named profiles.
func installedExtensions(env envscan.Environment, specs []AgentSpec) map[string]string {
	if env.HomeDir == "" || env.Kind == envscan.KindSSH {
		return nil
	}
	byExtension := map[string]string{}
	var ids []string
	for _, spec := range specs {
		if spec.Category != "Extension" {
			continue
		}
		lifecycle, _ := UninstallSpecForAgent(spec.ID)
		for _, id := range lifecycle.VSCodeExtensionIDs {
			ids = append(ids, id)
			byExtension[strings.ToLower(id)] = spec.ID
		}
	}
	if len(ids) == 0 {
		return nil
	}
	hosts := desktopIDEHosts
	if env.Kind == envscan.KindWSL {
		hosts = []ideHostSpec{
			{id: "vscode", extDirRel: ".vscode-server/extensions", userDataRel: ".vscode-server/data"},
			{id: "vscode_insiders", extDirRel: ".vscode-server-insiders/extensions", userDataRel: ".vscode-server-insiders/data"},
			{id: "cursor", extDirRel: ".cursor-server/extensions", userDataRel: ".cursor-server/data"},
		}
	}
	installed := map[string]string{}
	for _, host := range hosts {
		data := env.JoinAppData(host.userDataRel)
		if env.Kind == envscan.KindWSL {
			data = env.JoinHome(filepath.FromSlash(host.userDataRel))
		}
		root := env.JoinHome(filepath.FromSlash(host.extDirRel))
		locations, _ := inspectIDEExtensionLocations(DiscoveredAgent{Env: env}, host.id, host.label, root, data, "", ids)
		for _, loc := range locations {
			id := byExtension[strings.ToLower(loc.ExtensionID)]
			if _, ok := installed[id]; !ok {
				installed[id] = loc.Version
			}
		}
	}
	return installed
}

type extensionProfile struct {
	id       string
	name     string
	manifest string
	named    bool
	known    bool
}

type profileExtension struct {
	Identifier struct {
		ID string `json:"id"`
	} `json:"identifier"`
	Version          string          `json:"version"`
	RelativeLocation string          `json:"relativeLocation"`
	Location         json.RawMessage `json:"location"`
	Metadata         struct {
		IsApplicationScoped bool `json:"isApplicationScoped"`
	} `json:"metadata"`
	dir string
}

// VS Code stores profile registrations in User/globalStorage/storage.json.
// Unregistered profile directories remain visible but cannot produce a guessed CLI target.
func readExtensionProfiles(userDataDir, extensionRoot string) ([]extensionProfile, error) {
	defaultManifest := filepath.Join(extensionRoot, "extensions.json")
	profiles := []extensionProfile{{id: "default", name: i18n.T("t_common_default"), manifest: defaultManifest, known: true}}
	if strings.TrimSpace(userDataDir) == "" {
		return profiles, errors.New("cannot verify IDE profiles: missing user data directory")
	}
	profilesRoot := filepath.Join(userDataDir, "User", "profiles")
	statePath := filepath.Join(userDataDir, "User", "globalStorage", "storage.json")
	var problems []error
	registered := map[string]bool{}
	names := map[string]bool{}
	stateBytes, err := os.ReadFile(statePath)
	if err == nil {
		var state map[string]json.RawMessage
		if err := json.Unmarshal(stateBytes, &state); err != nil || state == nil {
			problems = append(problems, fmt.Errorf("cannot parse IDE profile registry %s", statePath))
		} else if raw, ok := state["userDataProfiles"]; ok {
			var stored []struct {
				Name            string          `json:"name"`
				Location        json.RawMessage `json:"location"`
				UseDefaultFlags struct {
					Extensions bool `json:"extensions"`
				} `json:"useDefaultFlags"`
			}
			if err := json.Unmarshal(raw, &stored); err != nil || !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("[")) {
				problems = append(problems, fmt.Errorf("invalid userDataProfiles in %s", statePath))
			} else {
				for _, item := range stored {
					location, err := resolveProfileLocation(item.Location, profilesRoot)
					if err != nil || strings.TrimSpace(item.Name) == "" {
						problems = append(problems, fmt.Errorf("invalid profile registration in %s", statePath))
						continue
					}
					key := normCleanupKey(location, hostIsWindows())
					if registered[key] || names[item.Name] {
						problems = append(problems, fmt.Errorf("ambiguous IDE profile %q in %s", item.Name, statePath))
						continue
					}
					registered[key], names[item.Name] = true, true
					manifest := filepath.Join(location, "extensions.json")
					if item.UseDefaultFlags.Extensions || filepath.Base(location) == "agents" {
						manifest = defaultManifest
					}
					profiles = append(profiles, extensionProfile{
						id: "profile:" + filepath.Base(location), name: item.Name,
						manifest: manifest, named: true, known: filepath.Base(location) != "agents",
					})
				}
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		problems = append(problems, fmt.Errorf("read IDE profile registry: %w", err))
	}
	entries, err := os.ReadDir(profilesRoot)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		problems = append(problems, fmt.Errorf("inspect IDE profiles: %w", err))
	}
	var profileDirs []string
	for _, entry := range entries {
		if !entry.IsDir() && entry.Type()&os.ModeSymlink == 0 {
			continue
		}
		location := filepath.Join(profilesRoot, entry.Name())
		if entry.Name() == "builtin" {
			children, err := os.ReadDir(location)
			if err != nil {
				problems = append(problems, fmt.Errorf("inspect built-in IDE profiles: %w", err))
			}
			for _, child := range children {
				if child.IsDir() || child.Type()&os.ModeSymlink != 0 {
					profileDirs = append(profileDirs, filepath.Join(location, child.Name()))
				}
			}
			continue
		}
		profileDirs = append(profileDirs, location)
	}
	for _, location := range profileDirs {
		if registered[normCleanupKey(location, hostIsWindows())] {
			continue
		}
		manifest := filepath.Join(location, "extensions.json")
		if _, err := os.Stat(manifest); errors.Is(err, os.ErrNotExist) {
			continue
		}
		profiles = append(profiles, extensionProfile{
			id: "profile:" + filepath.Base(location), name: filepath.Base(location), manifest: manifest, named: true,
		})
		problems = append(problems, fmt.Errorf("cannot resolve the CLI name of IDE profile %s", location))
	}
	return profiles, errors.Join(problems...)
}

func resolveProfileLocation(raw json.RawMessage, root string) (string, error) {
	var relative string
	if json.Unmarshal(raw, &relative) == nil {
		if relative != "" && !strings.Contains(relative, ":") {
			location := filepath.Clean(filepath.Join(root, filepath.FromSlash(relative)))
			if validProfileLocation(location, root) {
				return location, nil
			}
		}
	}
	location, err := localExtensionURI(raw)
	if err != nil || !validProfileLocation(location, root) {
		return "", errors.New("profile location is outside the IDE profiles directory")
	}
	return location, nil
}

func validProfileLocation(location, root string) bool {
	parent := normCleanupKey(filepath.Dir(location), hostIsWindows())
	return pathStartsWithDir(location, root, hostIsWindows()) &&
		(parent == normCleanupKey(root, hostIsWindows()) || parent == normCleanupKey(filepath.Join(root, "builtin"), hostIsWindows()))
}

func localExtensionURI(raw json.RawMessage) (string, error) {
	var value struct {
		Scheme    string `json:"scheme"`
		Authority string `json:"authority"`
		Path      string `json:"path"`
	}
	var encoded string
	if json.Unmarshal(raw, &encoded) == nil {
		u, err := url.Parse(encoded)
		if err != nil {
			return "", err
		}
		value.Scheme, value.Authority, value.Path = u.Scheme, u.Host, u.Path
	} else if err := json.Unmarshal(raw, &value); err != nil {
		return "", err
	}
	if value.Scheme != "file" || value.Path == "" {
		return "", errors.New("extension location is not a local file URI")
	}
	p := value.Path
	if value.Authority != "" {
		p = "//" + value.Authority + "/" + strings.TrimLeft(p, "/")
	} else if hostIsWindows() && len(p) > 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	p = filepath.Clean(filepath.FromSlash(p))
	if !filepath.IsAbs(p) {
		return "", errors.New("extension location must be absolute")
	}
	return p, nil
}

func readProfileExtensions(manifest, extensionRoot string) ([]profileExtension, bool, error) {
	raw, err := os.ReadFile(manifest)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var entries []profileExtension
	if err := json.Unmarshal(raw, &entries); err != nil || !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("[")) {
		return nil, true, fmt.Errorf("invalid extension profile manifest %s", manifest)
	}
	seen := map[string]bool{}
	for i := range entries {
		entry := &entries[i]
		id := strings.ToLower(strings.TrimSpace(entry.Identifier.ID))
		if id == "" || seen[id] {
			return nil, true, fmt.Errorf("invalid or duplicate extension registration in %s", manifest)
		}
		seen[id] = true
		if entry.RelativeLocation != "" {
			entry.dir = filepath.Clean(filepath.Join(extensionRoot, filepath.FromSlash(entry.RelativeLocation)))
		} else {
			entry.dir, err = localExtensionURI(entry.Location)
			if err != nil {
				return nil, true, fmt.Errorf("invalid extension location in %s: %w", manifest, err)
			}
		}
		if !pathStartsWithDir(entry.dir, extensionRoot, hostIsWindows()) ||
			normCleanupKey(entry.dir, hostIsWindows()) == normCleanupKey(extensionRoot, hostIsWindows()) {
			return nil, true, fmt.Errorf("extension location is outside %s", extensionRoot)
		}
	}
	return entries, true, nil
}

func inspectIDEExtensionLocations(ag DiscoveredAgent, hostID, hostLabel, extensionRoot, userDataDir, cli string, extensionIDs []string) ([]AgentInstallLocation, error) {
	dirs, err := os.ReadDir(extensionRoot)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("inspect %s extensions: %w", hostLabel, err)
	}
	profiles, profileErr := readExtensionProfiles(userDataDir, extensionRoot)
	problems := []error{profileErr}
	allowed := map[string]bool{}
	for _, id := range extensionIDs {
		allowed[strings.ToLower(id)] = true
	}
	manifests := map[string][]profileExtension{}
	for _, profile := range profiles {
		if _, loaded := manifests[profile.manifest]; loaded {
			continue
		}
		entries, exists, err := readProfileExtensions(profile.manifest, extensionRoot)
		if err != nil {
			problems = append(problems, fmt.Errorf("read %s profile %q: %w", hostLabel, profile.name, err))
		}
		if !exists && err == nil && profile.id == "default" {
			// Older IDE versions may not yet have migrated their default manifest.
			seen := map[string]bool{}
			for _, dir := range dirs {
				if !dir.IsDir() {
					continue
				}
				for _, id := range extensionIDs {
					prefix := strings.ToLower(id) + "-"
					path := filepath.Join(extensionRoot, dir.Name())
					if seen[strings.ToLower(id)] || !strings.HasPrefix(strings.ToLower(dir.Name()), prefix) || isVSCodeExtensionRemoved(path, id) {
						continue
					}
					entry := profileExtension{Version: dir.Name()[len(prefix):], dir: path}
					entry.Identifier.ID = id
					entries = append(entries, entry)
					seen[strings.ToLower(id)] = true
				}
			}
		}
		manifests[profile.manifest] = entries
	}
	inventoryErr := errors.Join(problems...)
	defaultManifest := filepath.Join(extensionRoot, "extensions.json")
	defaultEntries := manifests[defaultManifest]
	var locations []AgentInstallLocation
	for _, profile := range profiles {
		entries := append([]profileExtension(nil), manifests[profile.manifest]...)
		for _, global := range defaultEntries {
			if !global.Metadata.IsApplicationScoped || !allowed[strings.ToLower(global.Identifier.ID)] {
				continue
			}
			found := false
			for i := range entries {
				if strings.EqualFold(entries[i].Identifier.ID, global.Identifier.ID) {
					entries[i].Metadata.IsApplicationScoped = true
					found = true
					break
				}
			}
			if !found {
				entries = append(entries, global)
			}
		}
		for _, entry := range entries {
			if !allowed[strings.ToLower(entry.Identifier.ID)] {
				continue
			}
			loc := AgentInstallLocation{
				ID:   "ext:" + hostID + ":" + profile.id + ":" + strings.ToLower(entry.Identifier.ID),
				Kind: "extension", Channel: "vscode_ext", SourceLabel: hostLabel + " · " + profile.name,
				Path: entry.dir, Version: entry.Version, HostIDE: hostLabel, ExtensionID: entry.Identifier.ID,
				ProfileName: profile.name,
			}
			var shared []string
			for _, other := range profiles {
				if other.id != profile.id && (other.manifest == profile.manifest || entry.Metadata.IsApplicationScoped) {
					shared = append(shared, other.name)
				}
			}
			switch {
			case inventoryErr != nil:
				loc.UnavailableReason = inventoryErr.Error()
			case !profile.known:
				loc.UnavailableReason = "Cannot verify the IDE profile name; manage this extension in the IDE"
			case len(shared) > 0:
				loc.UnavailableReason = i18n.Tf("t_agents_uninst_profile_shared", i18n.Args{"profiles": strings.Join(shared, " / ")})
			case cli == "":
				loc.UnavailableReason = fmt.Sprintf("%s CLI not found; uninstall %s inside the IDE", hostLabel, entry.Identifier.ID)
			default:
				args := []string{"--uninstall-extension", entry.Identifier.ID, "--user-data-dir", userDataDir, "--extensions-dir", extensionRoot}
				profileName := ""
				if profile.named {
					args = append(args, "--profile", profile.name)
					profileName = profile.name
				}
				steps := []UninstallCommandStep{{Executable: cli, Args: args}}
				loc.Plan = &AgentUninstallPlan{
					AgentID: ag.Spec.ID, EnvID: ag.Env.ID, EnvKind: ag.Env.Kind,
					Kind: "extension", Channel: "vscode_ext", Path: entry.dir,
					Command: formatStepDisplayCommand(steps), Executable: cli, Args: args, Steps: steps,
					CanRunSilent: true, CanRunInTerminal: true,
					ExtensionDir: entry.dir, ExtensionID: entry.Identifier.ID, ExtensionRoot: extensionRoot,
					ExtensionProfileID: profile.id, ExtensionProfileName: profileName,
					ExtensionManifest: profile.manifest, ExtensionUserData: userDataDir,
				}
			}
			locations = append(locations, loc)
		}
	}
	return locations, inventoryErr
}

func extensionRemovedFromProfile(plan AgentUninstallPlan) bool {
	dir := plan.ExtensionDir
	if dir == "" {
		dir = plan.Path
	}
	if plan.ExtensionManifest == "" {
		return isVSCodeExtensionRemoved(dir, plan.ExtensionID)
	}
	entries, exists, err := readProfileExtensions(plan.ExtensionManifest, plan.ExtensionRoot)
	if err != nil {
		return false
	}
	if !exists && plan.ExtensionProfileID == "default" {
		return isVSCodeExtensionRemoved(dir, plan.ExtensionID)
	}
	for _, entry := range entries {
		if strings.EqualFold(entry.Identifier.ID, plan.ExtensionID) {
			return false
		}
	}
	return true
}
