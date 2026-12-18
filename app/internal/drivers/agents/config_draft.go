package registry

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/drivers/agents/contract"
	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/i18n"
)

// ConfigDraft keeps all text files of one editor session in memory. It is owned
// by the UI thread; a Clone is passed to the background save transaction.
type ConfigDraft struct {
	agent                  DiscoveredAgent
	files                  map[string]ConfigDraftFile
	order                  []string
	autoCompactSpec        contract.AutoCompactSpec
	initialAutoCompact     string
	initialWinEnv          autoCompactWinEnvSnapshot
	autoCompact            string
	autoCompactRCBaselines map[string]rcFileBaseline
	err                    error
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
	d, err := loadConfigDraft(agent, func(path string) (string, bool, time.Time, error) {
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
	if err != nil {
		return nil, err
	}
	if spec, ok := LookupAutoCompactSpec(agent.Spec.ID); ok && spec.StorageKind == contract.AutoCompactStorageEnv {
		d.autoCompactSpec = spec
		switch agent.Env.Kind {
		case envscan.KindWindows, "":
			d.initialWinEnv, err = readWinAutoCompactState(spec.KeyName)
			d.autoCompact = strings.TrimSpace(d.initialWinEnv.Value)
		case envscan.KindSSH:
			// 远程编辑器只支持原始文件。
		default:
			d.autoCompactRCBaselines, err = captureAutoCompactRCBaselines(agent.Env)
			if err == nil {
				d.autoCompact, err = shellAutoCompactValue(agent.Env, spec.KeyName, d.autoCompactRCBaselines)
			}
		}
		if err != nil {
			return nil, err
		}
		d.initialAutoCompact = d.autoCompact
	}
	return d, nil
}

// NewMemoryConfigDraft is also used by the isolated demo editor.
func NewMemoryConfigDraft(agent DiscoveredAgent, contents map[string]string) (*ConfigDraft, error) {
	d, err := loadConfigDraft(agent, func(path string) (string, bool, time.Time, error) {
		content, exists := contents[path]
		return content, exists, time.Time{}, nil
	})
	if err != nil {
		return nil, err
	}
	if spec, ok := LookupAutoCompactSpec(agent.Spec.ID); ok && spec.StorageKind == contract.AutoCompactStorageEnv {
		d.autoCompactSpec = spec
		d.initialAutoCompact = strings.TrimSpace(agent.Visual.AutoCompactThreshold)
		d.autoCompact = d.initialAutoCompact
	}
	return d, nil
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
	if len(d.autoCompactRCBaselines) > 0 {
		copy.autoCompactRCBaselines = make(map[string]rcFileBaseline, len(d.autoCompactRCBaselines))
		for k, v := range d.autoCompactRCBaselines {
			copy.autoCompactRCBaselines[k] = v
		}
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
	d.autoCompact = next.autoCompact
	return nil
}

// AutoCompactChanged reports whether an env-backed auto-compaction threshold differs from its loaded baseline.
func (d *ConfigDraft) AutoCompactChanged() bool {
	if !d.autoCompactSpec.Supported || d.autoCompactSpec.StorageKind != contract.AutoCompactStorageEnv {
		return false
	}
	return strings.TrimSpace(d.autoCompact) != strings.TrimSpace(d.initialAutoCompact)
}

func (d *ConfigDraft) MarkSaved() {
	for key, f := range d.files {
		f.Original, f.Existed = f.Content, f.File.Exists
		d.files[key] = f
	}
	d.initialAutoCompact = d.autoCompact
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
	// Phase 1: Validate and conflict-check all env-backed auto-compaction targets BEFORE writing any file.
	var (
		needWinEnvCommit bool
		winEnvNext       autoCompactWinEnvSnapshot
		winEnvSnapMeta   appcfg.SnapshotMeta
		winEnvRBEntry    appcfg.RollbackFileEntry
		plannedRC        []plannedRCWrite
		normAutoCompact  string
	)
	if d.AutoCompactChanged() {
		var cerr error
		normAutoCompact, cerr = NormalizeAutoCompactValue(d.autoCompactSpec, d.autoCompact)
		if cerr != nil {
			return SwitchConfigProfileResult{}, cerr
		}
		if d.agent.Env.Kind == envscan.KindSSH {
			return SwitchConfigProfileResult{}, i18n.NewError("t_err_auto_compact_env_ssh_unsupported", "Environment-backed compaction settings cannot be written over SSH.", nil, nil)
		}
		if d.agent.Env.Kind == envscan.KindWindows || d.agent.Env.Kind == "" {
			live, rerr := readWinAutoCompactState(d.autoCompactSpec.KeyName)
			if rerr != nil {
				return SwitchConfigProfileResult{}, rerr
			}
			if live != d.initialWinEnv {
				return SwitchConfigProfileResult{}, i18n.NewError("t_agents_drawer_external_modified", "Config file changed externally. Reload from disk before saving.", nil, nil)
			}
			// Phase 2 (Windows env): Create snapshot BEFORE committing any regular config files.
			meta, rbEntry, serr := createWindowsAutoCompactSnapshot(snapDir, d.agent.Spec.ID, live, maxKeep)
			if serr != nil {
				return SwitchConfigProfileResult{}, i18n.NewError("t_err_mapper_snapshot_failed", "Failed to create configuration snapshot", nil, serr)
			}
			regType := live.RegType
			if regType == 0 {
				regType = 1
			}
			needWinEnvCommit = true
			winEnvSnapMeta = meta
			winEnvRBEntry = rbEntry
			winEnvNext = autoCompactWinEnvSnapshot{
				Key:     d.autoCompactSpec.KeyName,
				Existed: normAutoCompact != "",
				Value:   normAutoCompact,
				RegType: regType,
			}
		} else {
			var perr error
			plannedRC, perr = planAutoCompactRCWrites(d.agent.Env, d.autoCompactSpec.KeyName, normAutoCompact, d.autoCompactRCBaselines)
			if perr != nil {
				return SwitchConfigProfileResult{}, perr
			}
			for j, p := range plannedRC {
				role := fmt.Sprintf("autocompact_rc_%d", j)
				targets = append(targets, DiscoveredFile{
					Spec:    ConfigFileSpec{Role: role, RelPath: filepath.Base(p.path), Editable: true},
					AbsPath: p.path,
					Format:  formats.FormatText,
					Exists:  p.existed,
				})
				files = append(files, ConfigProfileFile{
					Role:    role,
					RelPath: filepath.Base(p.path),
					Format:  formats.FormatText,
					Exists:  true,
					Content: p.updated,
				})
			}
		}
	}

	// Phase 3: Commit regular config files (and WSL shell RC files together in one atomic transaction).
	var res SwitchConfigProfileResult
	if len(files) > 0 {
		var err error
		res, err = applyConfigProfileFiles("", snapDir, maxKeep, ConfigProfile{AgentID: d.agent.Spec.ID, EnvID: d.agent.Env.ID, Files: files}, d.agent, targets)
		if err != nil {
			return SwitchConfigProfileResult{}, err
		}
	}

	// Phase 3b: Commit Windows user env; if this fails after regular files were committed, roll back all regular files.
	if needWinEnvCommit {
		if werr := writeWinAutoCompactState(winEnvNext); werr != nil {
			if rbErr := rollbackCommittedDraftFiles(res.RollbackFiles); rbErr != nil {
				joined := errors.Join(werr, rbErr)
				return SwitchConfigProfileResult{}, i18n.NewError(
					"t_err_profiles_switch_rollback_failed",
					"Switch failed and rollback also encountered errors (manual check required): {err}",
					i18n.Args{"err": joined.Error()},
					joined,
				)
			}
			return SwitchConfigProfileResult{}, werr
		}
		d.initialWinEnv = winEnvNext
		res.WrittenPaths = append(res.WrittenPaths, winAutoCompactTargetPath(winEnvNext.Key))
		res.BackupPaths = append(res.BackupPaths, winEnvSnapMeta.SnapPath)
		res.RollbackFiles = append(res.RollbackFiles, winEnvRBEntry)
	}

	if d.AutoCompactChanged() {
		d.autoCompact = normAutoCompact
		if len(plannedRC) > 0 {
			if d.autoCompactRCBaselines == nil {
				d.autoCompactRCBaselines = map[string]rcFileBaseline{}
			}
			for _, p := range plannedRC {
				d.autoCompactRCBaselines[filepath.Base(p.path)] = rcFileBaseline{existed: true, content: p.updated}
			}
		}
	}
	return res, nil
}

func rollbackCommittedDraftFiles(entries []appcfg.RollbackFileEntry) error {
	var rbErrs []error
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		if e.Kind != "" && e.Kind != "file" {
			continue
		}
		if e.ExistedBefore {
			raw, rerr := os.ReadFile(e.SnapshotPath)
			if rerr != nil {
				rbErrs = append(rbErrs, fmt.Errorf("read backup for %s: %w", filepath.Base(e.TargetPath), rerr))
				continue
			}
			if werr := profileWriteFileFn(e.TargetPath, raw, 0o600); werr != nil {
				rbErrs = append(rbErrs, fmt.Errorf("restore %s: %w", filepath.Base(e.TargetPath), werr))
			}
		} else {
			if rerr := os.Remove(e.TargetPath); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
				rbErrs = append(rbErrs, fmt.Errorf("remove %s: %w", filepath.Base(e.TargetPath), rerr))
			}
		}
	}
	return errors.Join(rbErrs...)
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
