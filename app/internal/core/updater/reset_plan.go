package updater

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/kit/applog"
	"agent_deck/internal/kit/secret_vault"
)

type ResetTarget struct {
	Path           string `json:"path"`
	Directory      bool   `json:"directory"`
	ExpectedSHA256 string `json:"expectedSHA256,omitempty"`
}

type ResetDataPlan struct {
	DataDir    string        `json:"dataDir"`
	ConfigFile string        `json:"configFile"`
	Targets    []ResetTarget `json:"targets"`
	Preserved  []string      `json:"preserved"`
}

// PlanResetData uses the active configuration, engine manifest, encrypted domains and
// recorded snapshot/backup manifests as ownership evidence. Unknown files stay intact.
func PlanResetData(dataDir, configFile string) (ResetDataPlan, error) {
	plan, err := ValidateResetDataPlan(ResetDataPlan{DataDir: dataDir, ConfigFile: configFile})
	if err != nil {
		return ResetDataPlan{}, err
	}
	if !resetPathWithoutLinks(plan.DataDir, plan.DataDir) {
		return ResetDataPlan{}, fmt.Errorf("data directory contains a symbolic link: %s", plan.DataDir)
	}
	known := map[string]ResetTarget{}
	add := func(path string, directory bool) {
		path = filepath.Clean(path)
		base := plan.DataDir
		if !resetPathWithin(base, path) {
			if plan.ConfigFile == "" || filepath.Dir(path) != filepath.Dir(plan.ConfigFile) {
				return
			}
			base = filepath.Dir(plan.ConfigFile)
		}
		if !resetPathWithoutLinks(base, path) {
			return
		}
		if stat, err := os.Lstat(path); err == nil && stat.IsDir() != directory {
			return
		}
		known[path] = ResetTarget{Path: path, Directory: directory}
	}
	addFile := func(path string) { add(path, false); add(path+".bak", false) }
	if plan.ConfigFile != "" {
		addFile(plan.ConfigFile)
	}
	var meta struct {
		LayoutVersion   int    `json:"layoutVersion"`
		AppVersion      string `json:"appVersion"`
		CoreEngine      string `json:"coreEngine"`
		AnalyticsEngine string `json:"analyticsEngine"`
		KVEngine        string `json:"kvEngine"`
	}
	metaPath := filepath.Join(plan.DataDir, "meta.json")
	verifiedRoot := readResetJSON(metaPath, &meta) && meta.LayoutVersion == appcfg.LayoutVersion && meta.AppVersion != "" && strings.HasPrefix(meta.CoreEngine, "Turso Rust") && strings.HasPrefix(meta.AnalyticsEngine, "DuckDB") && meta.KVEngine == "CockroachDB Pebble v2"
	if verifiedRoot {
		addFile(metaPath)
		for _, stem := range []string{"core/agent_deck.db", "analytics/metrics.duckdb", "search/fallback_fts.db"} {
			for _, suffix := range []string{"", "-wal", "-shm", "-journal", "-log", ".wal", ".tmp"} {
				add(filepath.Join(plan.DataDir, filepath.FromSlash(stem))+suffix, false)
			}
		}
		for _, rel := range []string{"kv/pebble", "search/zvec"} {
			add(filepath.Join(plan.DataDir, filepath.FromSlash(rel)), true)
		}
	}
	// State files live beside the actual --config file, including external configurations.
	cfgDir := filepath.Join(plan.DataDir, "config")
	if plan.ConfigFile != "" {
		cfgDir = filepath.Dir(plan.ConfigFile)
	}
	for name, keys := range map[string][]string{
		"code_workspace.json":   {"version", "canvas", "dock"},
		"command_snippets.json": {"version", "snippets"},
	} {
		path := filepath.Join(cfgDir, name)
		if resetJSONHasAll(path, keys...) || resetJSONHasAll(path+".bak", keys...) {
			addFile(path)
		}
	}
	for name, keys := range map[string][]string{
		"terminal_workspaces.json": {"id", "name"},
		"terminal_archives.json":   {"id", "createdAt", "archivedAt", "exitCode"},
		"terminal_themes.json":     {"id", "name", "palette", "background", "foreground"},
	} {
		path := filepath.Join(cfgDir, name)
		if resetJSONArrayHasAll(path, keys...) || resetJSONArrayHasAll(path+".bak", keys...) {
			addFile(path)
		}
	}

	for _, item := range []struct{ rel, domain string }{
		{"profiles/config_profiles.vault", "agent_deck.config_profiles.v1"},
		{"accounts/oauth_accounts.vault", "agent_deck.oauth.v1"},
	} {
		path := filepath.Join(plan.DataDir, filepath.FromSlash(item.rel))
		for _, candidate := range []string{path, path + ".bak"} {
			raw, err := os.ReadFile(candidate)
			if err == nil {
				if _, err := secretvault.UnprotectWithDomain(strings.TrimSpace(string(raw)), item.domain); err == nil {
					add(candidate, false)
				}
			}
		}
	}
	// Only schemas belonging to the corresponding AgentDeck feature are accepted.
	for rel, keys := range map[string][]string{
		"telemetry/heatmap_summary.json": {"schemaVersion", "installId", "hourlyUtc"},
		"rules/disk_rules_user.json":     {"schema_version", "version", "apps", "rules"},
		"rules/disk_rules_online.json":   {"schema_version", "version", "apps", "rules"},
		"rules/disk_rules_meta.json":     {"version", "feed_url", "fetched_at", "entry_count"},
	} {
		path := filepath.Join(plan.DataDir, filepath.FromSlash(rel))
		if resetJSONHasAll(path, keys...) {
			addFile(path)
		}
	}
	if resetJSONHasAll(filepath.Join(plan.DataDir, "telemetry/heatmap_summary.json"), "schemaVersion", "installId", "hourlyUtc") {
		add(filepath.Join(plan.DataDir, "telemetry/pending_events.jsonl"), false)
	}
	// Audit records provide exact source paths for old snapshot buckets.
	if records, err := appcfg.ListChangeLogs(plan.DataDir, 0); err == nil {
		snapRoot := filepath.Join(plan.DataDir, "snapshots")
		for _, rec := range records {
			entries := append([]appcfg.RollbackFileEntry(nil), rec.Files...)
			entries = append(entries, appcfg.RollbackFileEntry{TargetPath: rec.TargetPath, SnapshotPath: rec.SnapshotPath})
			for _, entry := range entries {
				if entry.SnapshotPath != "" && resetPathWithin(snapRoot, entry.SnapshotPath) {
					add(entry.SnapshotPath, false)
				}
				if rec.AgentID != "" && entry.TargetPath != "" {
					snapshots, _ := appcfg.ListSnapshots(snapRoot, rec.AgentID, entry.TargetPath)
					for _, snap := range snapshots {
						if resetPathWithin(snapRoot, snap.SnapPath) {
							add(snap.SnapPath, false)
						}
					}
				}
			}
		}
		if len(records) > 0 {
			add(filepath.Join(plan.DataDir, "logs/changelog.jsonl"), false)
		}
	}
	backupRoot := filepath.Join(plan.DataDir, "backups")
	entries, _ := os.ReadDir(backupRoot)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(backupRoot, entry.Name())
		var backup struct {
			Format     string    `json:"format"`
			ID         string    `json:"id"`
			AppVersion string    `json:"appVersion"`
			CreatedAt  time.Time `json:"createdAt"`
			Files      []struct {
				RelPath string `json:"relPath"`
				SHA256  string `json:"sha256"`
			} `json:"files"`
		}
		manifest := filepath.Join(dir, "backup_manifest.json")
		if !readResetJSON(manifest, &backup) || backup.ID != entry.Name() || backup.AppVersion == "" || backup.CreatedAt.IsZero() || backup.Files == nil {
			continue
		}
		valid := backup.Format == "agent_deck.backup.v1" || (backup.Format == "" && strings.HasPrefix(backup.ID, backup.CreatedAt.UTC().Format("20060102_150405")+"_"))
		for _, file := range backup.Files {
			digest, err := hex.DecodeString(file.SHA256)
			target := filepath.Join(dir, filepath.FromSlash(file.RelPath))
			if err != nil || len(digest) != 32 || file.RelPath == "" || target == dir || !resetPathWithin(dir, target) {
				valid = false
				break
			}
		}
		if !valid {
			continue
		}
		addFile(manifest)
		for _, file := range backup.Files {
			add(filepath.Join(dir, filepath.FromSlash(file.RelPath)), false)
		}
	}
	wsRoot := filepath.Join(plan.DataDir, "workspaces")
	entries, _ = os.ReadDir(wsRoot)
	for _, entry := range entries {
		path := filepath.Join(wsRoot, entry.Name())
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".deck_ws.json") && resetJSONHasAll(path, "version", "folders") {
			addFile(path)
		}
	}
	// Only owned AgentDeck structured logs, session sentinel and crash reports are eligible for reset.
	logsRoot := filepath.Join(plan.DataDir, "logs")
	if entries, lerr := os.ReadDir(logsRoot); lerr == nil {
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			path := filepath.Join(logsRoot, name)
			low := strings.ToLower(name)
			switch {
			case low == strings.ToLower(applog.SessionSentinelFileName):
				var sent struct {
					Schema    string `json:"schema"`
					PID       int    `json:"pid"`
					StartedAt string `json:"startedAt"`
				}
				if readResetJSON(path, &sent) && sent.Schema == applog.SessionSentinelSchema && sent.PID > 0 && sent.StartedAt != "" {
					add(path, false)
				}
			case applog.IsActiveLogFileName(name) || applog.IsManagedLogArchiveName(name):
				if applog.IsOwnedLogFile(path, strings.HasSuffix(low, ".gz")) {
					add(path, false)
				}
			}
		}
	}
	// Per-file ownership records leave unknown and modified temporary data untouched.
	tmpRoot := filepath.Join(plan.DataDir, "tmp")
	for _, file := range appcfg.OwnedTemporaryFiles(tmpRoot) {
		add(file.Path, false)
		add(file.OwnerPath, false)
		for path, digest := range map[string]string{file.Path: file.SHA256, file.OwnerPath: file.OwnerSHA256} {
			if target, ok := known[filepath.Clean(path)]; ok {
				target.ExpectedSHA256 = digest
				known[filepath.Clean(path)] = target
			}
		}
	}
	crashesRoot := filepath.Join(logsRoot, "crashes")
	if entries, cerr := os.ReadDir(crashesRoot); cerr == nil {
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if !applog.IsManagedCrashFileName(name) {
				continue
			}
			path := filepath.Join(crashesRoot, name)
			if isOwnedAgentDeckCrashFile(path, verifiedRoot) {
				add(path, false)
			}
		}
	}
	for _, target := range known {
		plan.Targets = append(plan.Targets, target)
	}
	sort.Slice(plan.Targets, func(i, j int) bool { return plan.Targets[i].Path < plan.Targets[j].Path })
	// Descend only through directories containing known targets. Whole unrelated trees
	// are listed once without scanning their contents.
	var collect func(string)
	collect = func(dir string) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, entry := range entries {
			path := filepath.Join(dir, entry.Name())
			if _, ok := known[path]; ok {
				continue
			}
			contains := false
			for owned := range known {
				if resetPathWithin(path, owned) && path != owned {
					contains = true
					break
				}
			}
			if contains && entry.IsDir() && resetPathWithoutLinks(plan.DataDir, path) {
				collect(path)
			} else {
				plan.Preserved = append(plan.Preserved, path)
			}
		}
	}
	collect(plan.DataDir)
	if plan.ConfigFile != "" && !resetPathWithin(plan.DataDir, filepath.Dir(plan.ConfigFile)) {
		collect(filepath.Dir(plan.ConfigFile))
	}
	sort.Strings(plan.Preserved)
	return plan, nil
}

func readResetJSON(path string, value any) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() > 16<<20 {
		return false
	}
	raw, err := os.ReadFile(path)
	return err == nil && json.Unmarshal(raw, value) == nil
}

func isOwnedAgentDeckCrashFile(path string, verifiedRoot bool) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if info.Size() == 0 {
		return verifiedRoot
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, 512)
	n, _ := f.Read(buf)
	head := string(buf[:n])
	if strings.Contains(head, applog.CrashReportHeader) || strings.Contains(head, applog.CrashReportSchema) {
		return true
	}
	if verifiedRoot && (strings.HasPrefix(head, "panic:") || strings.HasPrefix(head, "fatal error:") || strings.Contains(head, "goroutine ")) {
		return true
	}
	return false
}

func resetJSONHasAll(path string, keys ...string) bool {
	var obj map[string]json.RawMessage
	if !readResetJSON(path, &obj) || obj == nil {
		return false
	}
	for _, key := range keys {
		if _, ok := obj[key]; !ok {
			return false
		}
	}
	return true
}

func resetJSONArrayHasAll(path string, keys ...string) bool {
	var entries []map[string]json.RawMessage
	if !readResetJSON(path, &entries) || len(entries) == 0 {
		return false
	}
	for _, entry := range entries {
		for _, key := range keys {
			if _, ok := entry[key]; !ok {
				return false
			}
		}
	}
	return true
}

func resetPathWithin(root, path string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel)
}

func resetPathWithoutLinks(root, path string) bool {
	if !resetPathWithin(root, path) {
		return false
	}
	// Inspect every existing ancestor, including junctions above the selected root.
	for current := filepath.Clean(path); ; current = filepath.Dir(current) {
		if stat, err := os.Lstat(current); err == nil {
			if stat.Mode()&os.ModeSymlink != 0 {
				return false
			}
		} else if !os.IsNotExist(err) {
			return false
		}
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
	}
	return true
}
