package registry

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agent_deck/internal/drivers/agents/contract"
	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/i18n"
)

// ConfigDraft keeps all text files of one editor session in memory. It is owned
// by the UI thread; a Clone is passed to the background save transaction.
type ConfigDraft struct {
	agent DiscoveredAgent
	files map[string]ConfigDraftFile
	order []string
	err   error
}

type ConfigDraftFile struct {
	File     DiscoveredFile
	Original string
	Content  string
	Existed  bool
	ModTime  time.Time
}

func configDraftTargets(agent DiscoveredAgent) []DiscoveredFile {
	files := append([]DiscoveredFile(nil), agent.Files...)
	// These are the same sibling paths used by the existing visual mappers.
	companions := map[string]func() DiscoveredFile{
		"codex": func() DiscoveredFile {
			return DiscoveredFile{Spec: ConfigFileSpec{Role: "auth", Editable: true}, AbsPath: resolveCodexAuthPath(agent, resolveRolePath(agent, "config")), Format: formats.FormatJSON}
		},
		"gemini": func() DiscoveredFile {
			return DiscoveredFile{Spec: ConfigFileSpec{Role: "settings", Editable: true}, AbsPath: resolveGeminiSettingsPath(agent, resolveRolePath(agent, "env")), Format: formats.FormatJSON}
		},
	}
	if companion := companions[contract.DefaultRegistry.ResolveID(agent.Spec.ID)]; companion != nil {
		files = append(files, companion())
	}
	return files
}

// LoadConfigDraft performs disk reads only at load time, before entering the UI.
func LoadConfigDraft(agent DiscoveredAgent) (*ConfigDraft, error) {
	return loadConfigDraft(agent, func(path string) (string, bool, time.Time, error) {
		raw, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			return "", false, time.Time{}, nil
		}
		if err != nil {
			return "", false, time.Time{}, err
		}
		st, err := os.Stat(path)
		if err != nil {
			return "", false, time.Time{}, err
		}
		return string(raw), true, st.ModTime(), nil
	})
}

// NewMemoryConfigDraft is also used by the isolated demo editor.
func NewMemoryConfigDraft(agent DiscoveredAgent, contents map[string]string) (*ConfigDraft, error) {
	return loadConfigDraft(agent, func(path string) (string, bool, time.Time, error) {
		content, exists := contents[path]
		return content, exists, time.Time{}, nil
	})
}

func loadConfigDraft(agent DiscoveredAgent, read func(string) (string, bool, time.Time, error)) (*ConfigDraft, error) {
	d := &ConfigDraft{agent: agent, files: map[string]ConfigDraftFile{}}
	d.agent.configDraft = nil
	d.agent.Files = nil
	for _, f := range configDraftTargets(agent) {
		if strings.TrimSpace(f.AbsPath) == "" || isRemoteProfilePath(f.AbsPath) || effectiveDiscoveredFormat(f) == formats.FormatSQLite {
			continue
		}
		key := cleanComparePath(f.AbsPath)
		if _, exists := d.files[key]; exists {
			continue
		}
		content, exists, mtime, err := read(f.AbsPath)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", f.AbsPath, err)
		}
		f.Format = effectiveDiscoveredFormat(f)
		f.Exists = exists
		d.files[key] = ConfigDraftFile{File: f, Original: content, Content: content, Existed: exists, ModTime: mtime}
		d.order = append(d.order, key)
		d.agent.Files = append(d.agent.Files, f)
	}
	return d, nil
}

func (d *ConfigDraft) Clone() *ConfigDraft {
	copy := *d
	copy.files = make(map[string]ConfigDraftFile, len(d.files))
	for key, file := range d.files {
		copy.files[key] = file
	}
	copy.err = nil
	return &copy
}

func (d *ConfigDraft) File(path string) (ConfigDraftFile, bool) {
	f, ok := d.files[cleanComparePath(path)]
	return f, ok
}

func (d *ConfigDraft) Files() []ConfigDraftFile {
	files := make([]ConfigDraftFile, 0, len(d.order))
	for _, key := range d.order {
		files = append(files, d.files[key])
	}
	return files
}

func (d *ConfigDraft) SetText(path, content string) error {
	key := cleanComparePath(path)
	f, ok := d.files[key]
	if !ok {
		return fmt.Errorf("configuration file is outside the draft: %s", path)
	}
	f.Content = content
	f.File.Exists = true
	d.files[key] = f
	return nil
}

func (d *ConfigDraft) Visual() (VisualConfig, error) {
	shadow := d.agent
	shadow.configDraft = d
	d.err = nil
	v := ReadVisualConfig(shadow)
	return v, d.err
}

func (d *ConfigDraft) ApplyVisual(visual VisualConfig) error {
	next := d.Clone()
	shadow := next.agent
	shadow.configDraft = next
	if err := ApplyVisualConfig(shadow, visual, "", 0); err != nil {
		return err
	}
	if next.err != nil {
		return next.err
	}
	d.files = next.files
	return nil
}

func (d *ConfigDraft) MarkSaved() {
	for key, f := range d.files {
		f.Original, f.Existed = f.Content, f.File.Exists
		d.files[key] = f
	}
}

// Save validates every changed file before the existing snapshot/rollback transaction.
func (d *ConfigDraft) Save(snapDir string, maxKeep int) (SwitchConfigProfileResult, error) {
	oauthSwitchMu.Lock()
	defer oauthSwitchMu.Unlock()
	var targets []DiscoveredFile
	var files []ConfigProfileFile
	for i, key := range d.order {
		f := d.files[key]
		if f.Content == f.Original && f.File.Exists == f.Existed {
			continue
		}
		if err := formats.Validate(f.File.Format, f.Content); err != nil {
			return SwitchConfigProfileResult{}, err
		}
		raw, err := os.ReadFile(f.File.AbsPath)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return SwitchConfigProfileResult{}, err
		}
		if (err == nil) != f.Existed || (err == nil && string(raw) != f.Original) {
			return SwitchConfigProfileResult{}, i18n.NewError("t_agents_drawer_external_modified", "Config file changed externally. Reload from disk before saving.", nil, nil)
		}
		target := f.File
		target.Spec.Role = fmt.Sprintf("draft_%d", i)
		target.Spec.Editable = true
		targets = append(targets, target)
		files = append(files, ConfigProfileFile{Role: target.Spec.Role, RelPath: target.Spec.RelPath, Format: target.Format, Exists: true, Content: f.Content})
	}
	return applyConfigProfileFiles("", snapDir, maxKeep, ConfigProfile{AgentID: d.agent.Spec.ID, EnvID: d.agent.Env.ID, Files: files}, d.agent, targets)
}

func readAgentConfigFile(agent DiscoveredAgent, path string) ([]byte, error) {
	if d := agent.configDraft; d != nil {
		f, ok := d.File(path)
		if !ok {
			d.err = fmt.Errorf("configuration file is outside the draft: %s", path)
			return nil, d.err
		}
		if !f.File.Exists {
			return nil, os.ErrNotExist
		}
		if err := formats.Validate(f.File.Format, f.Content); err != nil {
			d.err = err
			return nil, err
		}
		return []byte(f.Content), nil
	}
	return readCachedFile(path)
}

func readAgentConfigOrDefault(agent DiscoveredAgent, path, fallback string) string {
	raw, err := readAgentConfigFile(agent, path)
	if err != nil {
		return fallback
	}
	return string(raw)
}

func saveAgentConfigFile(agent DiscoveredAgent, path string, format formats.Format, content, snapDir string, maxKeep int) error {
	if d := agent.configDraft; d != nil {
		if err := formats.Validate(format, content); err != nil {
			return err
		}
		return d.SetText(path, content)
	}
	return SaveRawConfig(agent.Spec.ID, path, format, content, snapDir, maxKeep)
}

func (d *ConfigDraft) applyProfile(profile ConfigProfile) (SwitchConfigProfileResult, error) {
	for _, f := range profile.Files {
		target, ok := matchProfileFileTarget(f, d.agent.Files)
		if !ok || !f.Exists {
			return SwitchConfigProfileResult{}, fmt.Errorf("unsupported configuration draft operation: %s", filepath.Base(f.RelPath))
		}
		if err := d.SetText(target.AbsPath, f.Content); err != nil {
			return SwitchConfigProfileResult{}, err
		}
	}
	return SwitchConfigProfileResult{}, nil
}
