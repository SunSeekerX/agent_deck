package agentrpc

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	envscan "agent_deck/internal/core/env"
	"github.com/BurntSushi/toml"
)

const (
	agyHookBundleKey            = "agent_deck_status"
	hookDefaultTimeoutSec       = 10
	codexInterruptMaxTimeoutSec = 3
	hookBackupSuffix            = ".pre_agent_deck"
)

// HookInstallStatus summarizes whether AgentDeck status hooks are installed for AGY and Codex
// inside a single Windows or WSL runtime environment.
type HookInstallStatus struct {
	EnvID          string `json:"envId"`
	EnvLabel       string `json:"envLabel"`
	AGYInstalled   bool   `json:"agyInstalled"`
	CodexInstalled bool   `json:"codexInstalled"`
	AGYPath        string `json:"agyPath"`
	CodexPath      string `json:"codexPath"`
}

type agyHookEventSpec struct {
	Name   string
	IsTool bool
}

var agyHookEvents = []agyHookEventSpec{
	{Name: "PreInvocation", IsTool: false},
	{Name: "PostInvocation", IsTool: false},
	{Name: "Stop", IsTool: false},
	{Name: "PreToolUse", IsTool: true},
	{Name: "PostToolUse", IsTool: true},
}

type codexHookEventSpec struct {
	Name      string
	SnakeName string
}

var codexHookEvents = []codexHookEventSpec{
	{Name: "SessionStart", SnakeName: "session_start"},
	{Name: "UserPromptSubmit", SnakeName: "user_prompt_submit"},
	{Name: "PreToolUse", SnakeName: "pre_tool_use"},
	{Name: "PermissionRequest", SnakeName: "permission_request"},
	{Name: "PostToolUse", SnakeName: "post_tool_use"},
	{Name: "Stop", SnakeName: "stop"},
	{Name: "Interrupt", SnakeName: "interrupt"},
}

type agyHookHandler struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

type agyToolMatcherGroup struct {
	Matcher string           `json:"matcher"`
	Hooks   []agyHookHandler `json:"hooks"`
}

type codexCommandHandler struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

type codexManagedMatcherGroup struct {
	Hooks []codexCommandHandler `json:"hooks"`
}

type codexHandlerCoord struct {
	GroupIdx   int
	HandlerIdx int
}

type codexHookTrustEntry struct {
	Key         string
	Enabled     bool
	TrustedHash string
}

type hookFileSnapshot struct {
	path    string
	existed bool
	data    []byte
	perm    os.FileMode
}

type hookWriteOp struct {
	snap    hookFileSnapshot
	data    []byte
	perm    os.FileMode
	changed bool
}

var (
	hookFileLocksMu sync.Mutex
	hookFileLocks   = make(map[string]*sync.Mutex)
)

func hookFileLockKey(filePath string) string {
	cleaned := filepath.Clean(strings.TrimSpace(filePath))
	cleaned = strings.ReplaceAll(cleaned, `\`, "/")
	return strings.ToLower(cleaned)
}

func lockHookFiles(paths ...string) func() {
	keys := make([]string, 0, len(paths))
	seen := make(map[string]bool, len(paths))
	for _, p := range paths {
		if strings.TrimSpace(p) == "" {
			continue
		}
		k := hookFileLockKey(p)
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)

	mus := make([]*sync.Mutex, 0, len(keys))
	hookFileLocksMu.Lock()
	for _, k := range keys {
		mu, ok := hookFileLocks[k]
		if !ok {
			mu = &sync.Mutex{}
			hookFileLocks[k] = mu
		}
		mus = append(mus, mu)
	}
	hookFileLocksMu.Unlock()

	for _, mu := range mus {
		mu.Lock()
	}
	return func() {
		for i := len(mus) - 1; i >= 0; i-- {
			mus[i].Unlock()
		}
	}
}

// InspectHookStatus passively inspects AGY and Codex hook installation state across all provided
// environments (Windows host and any WSL distros). It never modifies files or spawns processes.
func InspectHookStatus(envs []envscan.Environment) []HookInstallStatus {
	if len(envs) == 0 {
		return nil
	}
	out := make([]HookInstallStatus, 0, len(envs))
	for _, env := range envs {
		agyPath := env.JoinHome(".gemini", "config", "hooks.json")
		codexPath := env.JoinHome(".codex", "hooks.json")
		out = append(out, HookInstallStatus{
			EnvID:          env.ID,
			EnvLabel:       env.Label,
			AGYInstalled:   isAGYHooksInstalled(agyPath),
			CodexInstalled: isCodexHooksInstalled(codexPath),
			AGYPath:        agyPath,
			CodexPath:      codexPath,
		})
	}
	return out
}

// InstallHooks installs AgentDeck's AGY and Codex status hooks into the specified environment
// (Windows or WSL), translating hookExePath for execution inside that environment, preserving
// existing user hooks, unknown top-level JSON keys, and unrelated config.toml bytes, creating
// pre-write backups, and rolling back on partial failure.
func InstallHooks(env envscan.Environment, hookExePath string) error {
	targetEnv := effectiveEnv(env)
	if strings.TrimSpace(targetEnv.HomeDir) == "" {
		return fmt.Errorf("agentrpc: environment missing home directory")
	}
	if strings.TrimSpace(hookExePath) == "" {
		return fmt.Errorf("agentrpc: hook executable path is empty")
	}
	translatedExe, err := envscan.TranslatePathForEnv(hookExePath, targetEnv)
	if err != nil {
		return fmt.Errorf("agentrpc: translate hook executable path for %s: %w", targetEnv.Kind, err)
	}
	hookCmd := formatHookExeCommand(translatedExe, targetEnv)

	agyPath := targetEnv.JoinHome(".gemini", "config", "hooks.json")
	codexHooksPath := targetEnv.JoinHome(".codex", "hooks.json")
	codexConfigPath := targetEnv.JoinHome(".codex", "config.toml")

	unlock := lockHookFiles(agyPath, codexHooksPath, codexConfigPath)
	defer unlock()

	agyOp, err := prepareAGYHooksInstall(agyPath, hookCmd)
	if err != nil {
		return err
	}
	codexHooksOp, trustEntries, staleKeys, err := prepareCodexHooksInstall(codexHooksPath, targetEnv, hookCmd)
	if err != nil {
		return err
	}
	codexConfigOp, err := prepareCodexConfigTrustUpdate(codexConfigPath, targetEnv, trustEntries, staleKeys)
	if err != nil {
		return err
	}

	return commitHookWrites([]hookWriteOp{agyOp, codexHooksOp, codexConfigOp})
}

// UninstallHooks removes ONLY AgentDeck's managed bundle and hook entries from AGY hooks.json,
// Codex hooks.json, and Codex config.toml [hooks.state], leaving all user hooks untouched.
func UninstallHooks(env envscan.Environment) error {
	targetEnv := effectiveEnv(env)
	if strings.TrimSpace(targetEnv.HomeDir) == "" {
		return fmt.Errorf("agentrpc: environment missing home directory")
	}

	agyPath := targetEnv.JoinHome(".gemini", "config", "hooks.json")
	codexHooksPath := targetEnv.JoinHome(".codex", "hooks.json")
	codexConfigPath := targetEnv.JoinHome(".codex", "config.toml")

	unlock := lockHookFiles(agyPath, codexHooksPath, codexConfigPath)
	defer unlock()

	agyOp, err := prepareAGYHooksUninstall(agyPath)
	if err != nil {
		return err
	}
	codexHooksOp, removedKeys, err := prepareCodexHooksUninstall(codexHooksPath, targetEnv)
	if err != nil {
		return err
	}
	var codexConfigOp hookWriteOp
	if len(removedKeys) > 0 {
		codexConfigOp, err = prepareCodexConfigTrustUpdate(codexConfigPath, targetEnv, nil, removedKeys)
		if err != nil {
			return err
		}
	}

	return commitHookWrites([]hookWriteOp{agyOp, codexHooksOp, codexConfigOp})
}

// EnsureCodexProjectTrusted translates projectPath for env and ensures [projects.'<path>']
// exists in Codex config.toml with trust_level = "trusted", preserving existing comments and
// unrelated sections and validating TOML syntax before atomic write.
func EnsureCodexProjectTrusted(env envscan.Environment, projectPath string) error {
	targetEnv := effectiveEnv(env)
	if strings.TrimSpace(targetEnv.HomeDir) == "" {
		return fmt.Errorf("agentrpc: environment missing home directory")
	}
	translatedProject, err := envscan.TranslatePathForEnv(projectPath, targetEnv)
	if err != nil {
		return fmt.Errorf("agentrpc: translate project path for %s: %w", targetEnv.Kind, err)
	}
	translatedProject = cleanTargetPath(translatedProject, targetEnv)

	configPath := targetEnv.JoinHome(".codex", "config.toml")
	unlock := lockHookFiles(configPath)
	defer unlock()

	snap, err := captureHookFileSnapshot(configPath)
	if err != nil {
		return fmt.Errorf("agentrpc: read codex config.toml: %w", err)
	}
	existing := stripUTF8BOM(string(snap.data))

	doc, err := parseTOMLDocument(existing)
	if err != nil {
		return fmt.Errorf("agentrpc: parse existing codex config.toml: %w", err)
	}
	if hasCodexProjectEntry(doc, translatedProject, targetEnv) {
		return nil
	}

	eol := detectLineEnding(existing)
	block := fmt.Sprintf("[projects.%s]%strust_level = \"trusted\"", formatTOMLTableKey(translatedProject), eol)
	updated := appendTOMLBlock(existing, block, eol)

	if _, err := parseTOMLDocument(updated); err != nil {
		return fmt.Errorf("agentrpc: validate updated codex config.toml: %w", err)
	}
	return atomicWriteWithBackup(configPath, []byte(updated), 0o600)
}

func prepareAGYHooksInstall(agyPath, hookCmd string) (hookWriteOp, error) {
	snap, err := captureHookFileSnapshot(agyPath)
	if err != nil {
		return hookWriteOp{}, fmt.Errorf("agentrpc: read AGY hooks.json: %w", err)
	}

	root := map[string]json.RawMessage{}
	if trimmed := bytes.TrimSpace(snap.data); len(trimmed) > 0 {
		if err := json.Unmarshal(trimmed, &root); err != nil {
			return hookWriteOp{}, fmt.Errorf("agentrpc: parse AGY hooks.json: %w", err)
		}
		if root == nil {
			return hookWriteOp{}, fmt.Errorf("agentrpc: AGY hooks.json root must be a JSON object")
		}
	}

	bundle := make(map[string]any, len(agyHookEvents))
	for _, ev := range agyHookEvents {
		cmd := hookCmd + " hook antigravity " + ev.Name
		handler := agyHookHandler{
			Type:    "command",
			Command: cmd,
			Timeout: hookDefaultTimeoutSec,
		}
		if ev.IsTool {
			bundle[ev.Name] = []agyToolMatcherGroup{{
				Matcher: "*",
				Hooks:   []agyHookHandler{handler},
			}}
		} else {
			bundle[ev.Name] = []agyHookHandler{handler}
		}
	}

	bundleBytes, err := marshalCompactJSON(bundle)
	if err != nil {
		return hookWriteOp{}, fmt.Errorf("agentrpc: marshal AGY hook bundle: %w", err)
	}
	root[agyHookBundleKey] = bundleBytes

	out, err := marshalPrettyJSON(root)
	if err != nil {
		return hookWriteOp{}, fmt.Errorf("agentrpc: marshal AGY hooks.json: %w", err)
	}
	return hookWriteOp{
		snap:    snap,
		data:    out,
		perm:    0o600,
		changed: !snap.existed || !bytes.Equal(snap.data, out),
	}, nil
}

func prepareAGYHooksUninstall(agyPath string) (hookWriteOp, error) {
	snap, err := captureHookFileSnapshot(agyPath)
	if err != nil {
		return hookWriteOp{}, fmt.Errorf("agentrpc: read AGY hooks.json: %w", err)
	}
	trimmed := bytes.TrimSpace(snap.data)
	if len(trimmed) == 0 {
		return hookWriteOp{snap: snap}, nil
	}

	var root map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &root); err != nil {
		return hookWriteOp{}, fmt.Errorf("agentrpc: parse AGY hooks.json: %w", err)
	}
	if root == nil {
		return hookWriteOp{}, fmt.Errorf("agentrpc: AGY hooks.json root must be a JSON object")
	}
	if _, ok := root[agyHookBundleKey]; !ok {
		return hookWriteOp{snap: snap}, nil
	}
	delete(root, agyHookBundleKey)

	out, err := marshalPrettyJSON(root)
	if err != nil {
		return hookWriteOp{}, fmt.Errorf("agentrpc: marshal AGY hooks.json: %w", err)
	}
	return hookWriteOp{
		snap:    snap,
		data:    out,
		perm:    0o600,
		changed: !bytes.Equal(snap.data, out),
	}, nil
}

func isAGYHooksInstalled(agyPath string) bool {
	if strings.TrimSpace(agyPath) == "" {
		return false
	}
	unlock := lockHookFiles(agyPath)
	defer unlock()

	raw, err := os.ReadFile(agyPath)
	if err != nil {
		return false
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(bytes.TrimSpace(raw), &root); err != nil || root == nil {
		return false
	}
	bundleRaw, ok := root[agyHookBundleKey]
	if !ok {
		return false
	}
	var bundle map[string]json.RawMessage
	if err := json.Unmarshal(bundleRaw, &bundle); err != nil || bundle == nil {
		return false
	}
	for _, ev := range agyHookEvents {
		evRaw, exists := bundle[ev.Name]
		if !exists {
			return false
		}
		if ev.IsTool {
			var groups []agyToolMatcherGroup
			if err := json.Unmarshal(evRaw, &groups); err != nil {
				return false
			}
			found := false
			for _, g := range groups {
				for _, h := range g.Hooks {
					if isAgentDeckAGYHookCommand(h.Command, ev.Name) {
						found = true
						break
					}
				}
				if found {
					break
				}
			}
			if !found {
				return false
			}
		} else {
			var handlers []agyHookHandler
			if err := json.Unmarshal(evRaw, &handlers); err != nil {
				return false
			}
			found := false
			for _, h := range handlers {
				if isAgentDeckAGYHookCommand(h.Command, ev.Name) {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
	}
	return true
}

func prepareCodexHooksInstall(hooksPath string, env envscan.Environment, hookCmd string) (hookWriteOp, []codexHookTrustEntry, []string, error) {
	snap, err := captureHookFileSnapshot(hooksPath)
	if err != nil {
		return hookWriteOp{}, nil, nil, fmt.Errorf("agentrpc: read codex hooks.json: %w", err)
	}

	top := map[string]json.RawMessage{}
	events := map[string][]json.RawMessage{}
	if len(bytes.TrimSpace(snap.data)) > 0 {
		top, events, err = parseCodexHooksBytes(snap.data)
		if err != nil {
			return hookWriteOp{}, nil, nil, err
		}
	}

	sourcePath := resolveCodexSourcePathForEnv(hooksPath, env)
	trustEntries := make([]codexHookTrustEntry, 0, len(codexHookEvents))
	var staleKeys []string

	for _, ev := range codexHookEvents {
		kept, removedCoords, _, err := stripAgentDeckCodexGroups(ev.Name, events[ev.Name])
		if err != nil {
			return hookWriteOp{}, nil, nil, fmt.Errorf("agentrpc: clean codex hooks event %s: %w", ev.Name, err)
		}

		groupIdx := len(kept)
		timeoutSec := normalizeCodexHookTimeout(ev.SnakeName, hookDefaultTimeoutSec)
		cmd := hookCmd + " hook codex " + ev.Name
		groupBytes, err := marshalCompactJSON(codexManagedMatcherGroup{
			Hooks: []codexCommandHandler{{
				Type:    "command",
				Command: cmd,
				Timeout: timeoutSec,
			}},
		})
		if err != nil {
			return hookWriteOp{}, nil, nil, fmt.Errorf("agentrpc: marshal codex hook group %s: %w", ev.Name, err)
		}

		kept = append(kept, groupBytes)
		events[ev.Name] = kept

		key := fmt.Sprintf("%s:%s:%d:%d", sourcePath, ev.SnakeName, groupIdx, 0)
		trustEntries = append(trustEntries, codexHookTrustEntry{
			Key:         key,
			Enabled:     true,
			TrustedHash: computeCodexTrustedHash(ev.SnakeName, "", cmd, timeoutSec, false),
		})
		for _, old := range removedCoords {
			if old.GroupIdx != groupIdx || old.HandlerIdx != 0 {
				staleKeys = append(staleKeys, fmt.Sprintf("%s:%s:%d:%d", sourcePath, ev.SnakeName, old.GroupIdx, old.HandlerIdx))
			}
		}
	}

	eventsRaw, err := marshalCompactJSON(events)
	if err != nil {
		return hookWriteOp{}, nil, nil, fmt.Errorf("agentrpc: marshal codex hooks events: %w", err)
	}
	top["hooks"] = eventsRaw

	out, err := marshalPrettyJSON(top)
	if err != nil {
		return hookWriteOp{}, nil, nil, fmt.Errorf("agentrpc: marshal codex hooks.json: %w", err)
	}
	op := hookWriteOp{
		snap:    snap,
		data:    out,
		perm:    0o600,
		changed: !snap.existed || !bytes.Equal(snap.data, out),
	}
	return op, trustEntries, staleKeys, nil
}

func prepareCodexHooksUninstall(hooksPath string, env envscan.Environment) (hookWriteOp, []string, error) {
	snap, err := captureHookFileSnapshot(hooksPath)
	if err != nil {
		return hookWriteOp{}, nil, fmt.Errorf("agentrpc: read codex hooks.json: %w", err)
	}
	if len(bytes.TrimSpace(snap.data)) == 0 {
		return hookWriteOp{snap: snap}, nil, nil
	}

	top, events, err := parseCodexHooksBytes(snap.data)
	if err != nil {
		return hookWriteOp{}, nil, err
	}

	sourcePath := resolveCodexSourcePathForEnv(hooksPath, env)
	var removedKeys []string
	changed := false

	for _, ev := range codexHookEvents {
		existingGroups, ok := events[ev.Name]
		if !ok {
			continue
		}
		kept, removedCoords, removedAny, err := stripAgentDeckCodexGroups(ev.Name, existingGroups)
		if err != nil {
			return hookWriteOp{}, nil, fmt.Errorf("agentrpc: clean codex hooks event %s: %w", ev.Name, err)
		}
		if !removedAny {
			continue
		}
		changed = true
		for _, coord := range removedCoords {
			removedKeys = append(removedKeys, fmt.Sprintf("%s:%s:%d:%d", sourcePath, ev.SnakeName, coord.GroupIdx, coord.HandlerIdx))
		}
		if len(kept) == 0 {
			delete(events, ev.Name)
		} else {
			events[ev.Name] = kept
		}
	}

	if !changed {
		return hookWriteOp{snap: snap}, nil, nil
	}

	eventsRaw, err := marshalCompactJSON(events)
	if err != nil {
		return hookWriteOp{}, nil, fmt.Errorf("agentrpc: marshal codex hooks events: %w", err)
	}
	top["hooks"] = eventsRaw

	out, err := marshalPrettyJSON(top)
	if err != nil {
		return hookWriteOp{}, nil, fmt.Errorf("agentrpc: marshal codex hooks.json: %w", err)
	}
	op := hookWriteOp{
		snap:    snap,
		data:    out,
		perm:    0o600,
		changed: !bytes.Equal(snap.data, out),
	}
	return op, removedKeys, nil
}

func isCodexHooksInstalled(codexPath string) bool {
	if strings.TrimSpace(codexPath) == "" {
		return false
	}
	unlock := lockHookFiles(codexPath)
	defer unlock()

	raw, err := os.ReadFile(codexPath)
	if err != nil {
		return false
	}
	_, events, err := parseCodexHooksBytes(raw)
	if err != nil {
		return false
	}
	for _, ev := range codexHookEvents {
		groups := events[ev.Name]
		if len(groups) == 0 {
			return false
		}
		found := false
		for _, rawGroup := range groups {
			var g struct {
				Hooks []struct {
					Type    string `json:"type"`
					Command string `json:"command"`
				} `json:"hooks"`
			}
			if err := json.Unmarshal(rawGroup, &g); err != nil {
				continue
			}
			for _, h := range g.Hooks {
				if (h.Type == "" || h.Type == "command") && isAgentDeckCodexHookCommand(h.Command, ev.Name) {
					found = true
					break
				}
			}
			if found {
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func parseCodexHooksBytes(raw []byte) (map[string]json.RawMessage, map[string][]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	var top map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &top); err != nil {
		return nil, nil, fmt.Errorf("agentrpc: parse codex hooks.json: %w", err)
	}
	if top == nil {
		return nil, nil, fmt.Errorf("agentrpc: codex hooks.json root must be a JSON object")
	}
	events := map[string][]json.RawMessage{}
	if hooksRaw, ok := top["hooks"]; ok {
		h := bytes.TrimSpace(hooksRaw)
		if len(h) > 0 && !bytes.Equal(h, []byte("null")) {
			if err := json.Unmarshal(h, &events); err != nil {
				return nil, nil, fmt.Errorf("agentrpc: parse codex hooks.json hooks object: %w", err)
			}
			if events == nil {
				return nil, nil, fmt.Errorf("agentrpc: codex hooks.json hooks field must be an object")
			}
		}
	}
	return top, events, nil
}

func stripAgentDeckCodexGroups(eventName string, rawGroups []json.RawMessage) ([]json.RawMessage, []codexHandlerCoord, bool, error) {
	if len(rawGroups) == 0 {
		return nil, nil, false, nil
	}
	kept := make([]json.RawMessage, 0, len(rawGroups))
	var removedCoords []codexHandlerCoord
	removedAny := false

	for groupIdx, rawGroup := range rawGroups {
		var groupObj map[string]json.RawMessage
		if err := json.Unmarshal(rawGroup, &groupObj); err != nil || groupObj == nil {
			kept = append(kept, rawGroup)
			continue
		}
		hooksRaw, hasHooks := groupObj["hooks"]
		if !hasHooks {
			kept = append(kept, rawGroup)
			continue
		}
		var rawHandlers []json.RawMessage
		if err := json.Unmarshal(hooksRaw, &rawHandlers); err != nil {
			kept = append(kept, rawGroup)
			continue
		}

		keptHandlers := make([]json.RawMessage, 0, len(rawHandlers))
		removedInGroup := false
		for handlerIdx, rawHandler := range rawHandlers {
			var probe struct {
				Type    string `json:"type"`
				Command string `json:"command"`
			}
			if err := json.Unmarshal(rawHandler, &probe); err == nil &&
				(probe.Type == "" || probe.Type == "command") &&
				isAgentDeckCodexHookCommand(probe.Command, eventName) {
				removedInGroup = true
				removedAny = true
				removedCoords = append(removedCoords, codexHandlerCoord{
					GroupIdx:   groupIdx,
					HandlerIdx: handlerIdx,
				})
				continue
			}
			keptHandlers = append(keptHandlers, rawHandler)
		}

		if !removedInGroup {
			kept = append(kept, rawGroup)
			continue
		}
		if len(keptHandlers) == 0 {
			continue
		}
		newHooksRaw, err := marshalCompactJSON(keptHandlers)
		if err != nil {
			return nil, nil, false, err
		}
		groupObj["hooks"] = newHooksRaw
		updatedGroup, err := marshalCompactJSON(groupObj)
		if err != nil {
			return nil, nil, false, err
		}
		kept = append(kept, updatedGroup)
	}
	return kept, removedCoords, removedAny, nil
}

func prepareCodexConfigTrustUpdate(configPath string, env envscan.Environment, upsert []codexHookTrustEntry, removeKeys []string) (hookWriteOp, error) {
	snap, err := captureHookFileSnapshot(configPath)
	if err != nil {
		return hookWriteOp{}, fmt.Errorf("agentrpc: read codex config.toml: %w", err)
	}
	if len(upsert) == 0 && !snap.existed {
		return hookWriteOp{snap: snap}, nil
	}
	existing := stripUTF8BOM(string(snap.data))
	if _, err := parseTOMLDocument(existing); err != nil {
		return hookWriteOp{}, fmt.Errorf("agentrpc: parse existing codex config.toml: %w", err)
	}

	updated := existing
	if len(removeKeys) > 0 {
		updated = removeCodexHookTrustBlocks(updated, removeKeys, env)
	}
	if len(upsert) > 0 {
		updated = upsertCodexHookTrustBlocks(updated, upsert, env)
	}
	if updated == existing {
		return hookWriteOp{snap: snap}, nil
	}
	if _, err := parseTOMLDocument(updated); err != nil {
		return hookWriteOp{}, fmt.Errorf("agentrpc: validate updated codex config.toml: %w", err)
	}
	return hookWriteOp{
		snap:    snap,
		data:    []byte(updated),
		perm:    0o600,
		changed: true,
	}, nil
}

func normalizeCodexHookTimeout(eventSnake string, timeoutSec int) int {
	if eventSnake == "interrupt" || eventSnake == "session_end" {
		if timeoutSec <= 0 {
			return 1
		}
		if timeoutSec > codexInterruptMaxTimeoutSec {
			return codexInterruptMaxTimeoutSec
		}
		return timeoutSec
	}
	if timeoutSec <= 0 {
		return 600
	}
	return timeoutSec
}

func codexEventSupportsMatcher(eventSnake string) bool {
	switch eventSnake {
	case "pre_tool_use", "permission_request", "post_tool_use",
		"pre_compact", "post_compact", "session_start", "session_end",
		"subagent_start", "subagent_stop":
		return true
	default:
		return false
	}
}

// computeCodexTrustedHash matches Codex's codex-rs/hooks/src/engine/discovery.rs hook_hash +
// codex-rs/config/src/fingerprint.rs version_for_toml: recursively key-sorted compact JSON (no
// HTML escaping) hashed with SHA-256 and prefixed with "sha256:".
func computeCodexTrustedHash(eventSnake, matcher, command string, timeoutSec int, isAsync bool) string {
	handler := map[string]any{
		"async":   isAsync,
		"command": command,
		"timeout": normalizeCodexHookTimeout(eventSnake, timeoutSec),
		"type":    "command",
	}
	identity := map[string]any{
		"event_name": eventSnake,
		"hooks":      []any{handler},
	}
	if matcher != "" && codexEventSupportsMatcher(eventSnake) {
		identity["matcher"] = matcher
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(identity)
	serialized := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	sum := sha256.Sum256(serialized)
	return fmt.Sprintf("sha256:%x", sum)
}

func resolveCodexSourcePathForEnv(hostHooksPath string, env envscan.Environment) string {
	if translated, err := envscan.TranslatePathForEnv(hostHooksPath, env); err == nil && translated != "" {
		return cleanTargetPath(translated, env)
	}
	return hostHooksPath
}

func formatHookExeCommand(translatedExe string, env envscan.Environment) string {
	if env.Kind == envscan.KindWindows {
		if strings.ContainsAny(translatedExe, " \t&|<>^()%;,") {
			return `"` + translatedExe + `"`
		}
		return translatedExe
	}
	if isSafePOSIXBareToken(translatedExe) {
		return translatedExe
	}
	return "'" + strings.ReplaceAll(translatedExe, "'", `'\''`) + "'"
}

func isSafePOSIXBareToken(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			continue
		}
		switch c {
		case '/', '.', '_', '-', ':', '@', '+':
			continue
		default:
			return false
		}
	}
	return true
}

func isAgentDeckAGYHookCommand(cmd, eventName string) bool {
	return isAgentDeckHookCommand(cmd, "antigravity", eventName)
}

func isAgentDeckCodexHookCommand(cmd, eventName string) bool {
	return isAgentDeckHookCommand(cmd, "codex", eventName)
}

func isAgentDeckHookCommand(cmd, target, eventName string) bool {
	exe, rest, ok := splitLeadingExecutable(strings.TrimSpace(cmd))
	if !ok || !isAgentDeckBinaryName(exe) {
		return false
	}
	fields := strings.Fields(rest)
	return len(fields) == 3 && fields[0] == "hook" && fields[1] == target && fields[2] == eventName
}

func isAgentDeckBinaryName(exePath string) bool {
	base := strings.ToLower(pathBaseCrossPlatform(exePath))
	return base == "agent_deck" || base == "agent_deck.exe"
}

func pathBaseCrossPlatform(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if idx := strings.LastIndexAny(p, `/\`); idx >= 0 {
		return p[idx+1:]
	}
	return p
}

func splitLeadingExecutable(s string) (exe, rest string, ok bool) {
	if s == "" {
		return "", "", false
	}
	switch s[0] {
	case '"':
		end := strings.IndexByte(s[1:], '"')
		if end < 0 {
			return "", "", false
		}
		exe = s[1 : 1+end]
		rest = s[1+end+1:]
		if rest == "" || (rest[0] != ' ' && rest[0] != '\t') {
			return "", "", false
		}
		return exe, rest, true
	case '\'':
		var b strings.Builder
		i := 0
		for i < len(s) {
			if s[i] == '\'' {
				i++
				end := strings.IndexByte(s[i:], '\'')
				if end < 0 {
					return "", "", false
				}
				b.WriteString(s[i : i+end])
				i += end + 1
				continue
			}
			if i+1 < len(s) && s[i] == '\\' && s[i+1] == '\'' {
				b.WriteByte('\'')
				i += 2
				continue
			}
			if s[i] == ' ' || s[i] == '\t' {
				break
			}
			return "", "", false
		}
		if i >= len(s) || (s[i] != ' ' && s[i] != '\t') {
			return "", "", false
		}
		return b.String(), s[i:], true
	default:
		idx := strings.IndexAny(s, " \t")
		if idx <= 0 {
			return "", "", false
		}
		return s[:idx], s[idx:], true
	}
}

func cleanTargetPath(p string, env envscan.Environment) string {
	s := strings.TrimSpace(p)
	if env.Kind == envscan.KindWindows {
		s = strings.ReplaceAll(s, "/", `\`)
		for len(s) > 3 && strings.HasSuffix(s, `\`) {
			s = s[:len(s)-1]
		}
		return s
	}
	for len(s) > 1 && strings.HasSuffix(s, "/") {
		s = s[:len(s)-1]
	}
	return s
}

func normalizePathForCompare(p string, env envscan.Environment) string {
	cleaned := cleanTargetPath(p, env)
	if env.Kind == envscan.KindWindows || isWindowsStylePath(cleaned) {
		slashed := strings.ReplaceAll(cleaned, `\`, "/")
		for len(slashed) > 3 && strings.HasSuffix(slashed, "/") {
			slashed = slashed[:len(slashed)-1]
		}
		return strings.ToLower(slashed)
	}
	return cleaned
}

func isWindowsStylePath(p string) bool {
	return (len(p) >= 2 && p[1] == ':' && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z'))) ||
		strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, `//`)
}

func codexTrustKeysEqual(a, b string, env envscan.Environment) bool {
	if a == b {
		return true
	}
	srcA, sufA, okA := splitCodexTrustKey(a)
	srcB, sufB, okB := splitCodexTrustKey(b)
	if !okA || !okB || sufA != sufB {
		return false
	}
	return normalizePathForCompare(srcA, env) == normalizePathForCompare(srcB, env)
}

func splitCodexTrustKey(key string) (sourcePath, suffix string, ok bool) {
	c3 := strings.LastIndexByte(key, ':')
	if c3 <= 0 {
		return "", "", false
	}
	c2 := strings.LastIndexByte(key[:c3], ':')
	if c2 <= 0 {
		return "", "", false
	}
	c1 := strings.LastIndexByte(key[:c2], ':')
	if c1 <= 0 {
		return "", "", false
	}
	return key[:c1], key[c1:], true
}

func hasCodexProjectEntry(doc map[string]any, translatedProject string, env envscan.Environment) bool {
	projects, ok := doc["projects"].(map[string]any)
	if !ok {
		return false
	}
	want := normalizePathForCompare(translatedProject, env)
	for existingKey := range projects {
		if normalizePathForCompare(existingKey, env) == want {
			return true
		}
	}
	return false
}

// Byte-preserving TOML scanner & minimal block editor.

type tomlScanState struct {
	delim byte // 0 = structural, '"' = inside """...""", '\'' = inside '''...'''
}

type tomlTableBlock struct {
	start    int
	end      int
	segments []string
	isArray  bool
}

func scanTOMLTableBlocks(content string) []tomlTableBlock {
	var blocks []tomlTableBlock
	state := tomlScanState{}
	cursor := 0
	for cursor < len(content) {
		nl := strings.IndexByte(content[cursor:], '\n')
		var lineEnd, nextCursor int
		if nl == -1 {
			lineEnd = len(content)
			nextCursor = len(content)
		} else {
			lineEnd = cursor + nl
			nextCursor = lineEnd + 1
		}
		line := strings.TrimSuffix(content[cursor:lineEnd], "\r")
		if state.delim == 0 {
			if segs, isArr, ok := parseTOMLTableHeader(line); ok {
				if len(blocks) > 0 {
					blocks[len(blocks)-1].end = cursor
				}
				blocks = append(blocks, tomlTableBlock{
					start:    cursor,
					end:      len(content),
					segments: segs,
					isArray:  isArr,
				})
			}
		}
		state = advanceTOMLScanState(state, line)
		cursor = nextCursor
	}
	return blocks
}

func advanceTOMLScanState(state tomlScanState, line string) tomlScanState {
	i := 0
	for i < len(line) {
		switch state.delim {
		case '"':
			if line[i] == '\\' {
				i += 2
				continue
			}
			if strings.HasPrefix(line[i:], `"""`) {
				i += 3
				for extra := 0; extra < 2 && i < len(line) && line[i] == '"'; extra++ {
					i++
				}
				state.delim = 0
				continue
			}
			i++
		case '\'':
			if strings.HasPrefix(line[i:], `'''`) {
				i += 3
				for extra := 0; extra < 2 && i < len(line) && line[i] == '\''; extra++ {
					i++
				}
				state.delim = 0
				continue
			}
			i++
		default:
			c := line[i]
			if c == '#' {
				return state
			}
			if strings.HasPrefix(line[i:], `"""`) {
				state.delim = '"'
				i += 3
				continue
			}
			if strings.HasPrefix(line[i:], `'''`) {
				state.delim = '\''
				i += 3
				continue
			}
			if c == '"' {
				i++
				for i < len(line) {
					if line[i] == '\\' {
						i += 2
						continue
					}
					if line[i] == '"' {
						i++
						break
					}
					i++
				}
				continue
			}
			if c == '\'' {
				i++
				for i < len(line) {
					if line[i] == '\'' {
						i++
						break
					}
					i++
				}
				continue
			}
			i++
		}
	}
	return state
}

func parseTOMLTableHeader(line string) (segments []string, isArray bool, ok bool) {
	s := strings.TrimLeft(line, " \t")
	if !strings.HasPrefix(s, "[") {
		return nil, false, false
	}
	if strings.HasPrefix(s, "[[") {
		isArray = true
		s = s[2:]
	} else {
		s = s[1:]
	}

	for {
		s = strings.TrimLeft(s, " \t")
		if len(s) == 0 {
			return nil, false, false
		}
		var seg string
		switch s[0] {
		case '\'':
			end := strings.IndexByte(s[1:], '\'')
			if end < 0 {
				return nil, false, false
			}
			seg = s[1 : 1+end]
			s = s[1+end+1:]
		case '"':
			end := findTOMLBasicStringEnd(s)
			if end < 0 {
				return nil, false, false
			}
			unesc, uerr := unescapeTOMLBasicString(s[1:end])
			if uerr != nil {
				return nil, false, false
			}
			seg = unesc
			s = s[end+1:]
		default:
			n := 0
			for n < len(s) && isTOMLBareKeyByte(s[n]) {
				n++
			}
			if n == 0 {
				return nil, false, false
			}
			seg = s[:n]
			s = s[n:]
		}
		segments = append(segments, seg)

		s = strings.TrimLeft(s, " \t")
		if len(s) > 0 && s[0] == '.' {
			s = s[1:]
			continue
		}
		break
	}

	if isArray {
		if !strings.HasPrefix(s, "]]") {
			return nil, false, false
		}
		s = s[2:]
	} else {
		if !strings.HasPrefix(s, "]") {
			return nil, false, false
		}
		s = s[1:]
	}

	s = strings.TrimLeft(s, " \t")
	if s != "" && s[0] != '#' {
		return nil, false, false
	}
	return segments, isArray, len(segments) > 0
}

func isTOMLBareKeyByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

func findTOMLBasicStringEnd(s string) int {
	for i := 1; i < len(s); i++ {
		if s[i] == '\\' {
			i++
			continue
		}
		if s[i] == '"' {
			return i
		}
	}
	return -1
}

func unescapeTOMLBasicString(raw string) (string, error) {
	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			b.WriteByte(raw[i])
			continue
		}
		i++
		if i >= len(raw) {
			return "", fmt.Errorf("dangling escape")
		}
		switch raw[i] {
		case 'b':
			b.WriteByte('\b')
		case 't':
			b.WriteByte('\t')
		case 'n':
			b.WriteByte('\n')
		case 'f':
			b.WriteByte('\f')
		case 'r':
			b.WriteByte('\r')
		case '"':
			b.WriteByte('"')
		case '\\':
			b.WriteByte('\\')
		case 'u':
			if i+4 >= len(raw) {
				return "", fmt.Errorf("short \\u escape")
			}
			v, err := strconv.ParseUint(raw[i+1:i+5], 16, 32)
			if err != nil {
				return "", err
			}
			b.WriteRune(rune(v))
			i += 4
		case 'U':
			if i+8 >= len(raw) {
				return "", fmt.Errorf("short \\U escape")
			}
			v, err := strconv.ParseUint(raw[i+1:i+9], 16, 32)
			if err != nil {
				return "", err
			}
			b.WriteRune(rune(v))
			i += 8
		default:
			return "", fmt.Errorf("unknown escape \\%c", raw[i])
		}
	}
	return b.String(), nil
}

func formatTOMLTableKey(key string) string {
	canLiteral := true
	for _, r := range key {
		if r == '\'' || r < 0x20 || r == 0x7f {
			canLiteral = false
			break
		}
	}
	if canLiteral {
		return "'" + key + "'"
	}
	return `"` + escapeTOMLBasicString(key) + `"`
}

func escapeTOMLBasicString(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 8)
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\b':
			b.WriteString(`\b`)
		case '\t':
			b.WriteString(`\t`)
		case '\n':
			b.WriteString(`\n`)
		case '\f':
			b.WriteString(`\f`)
		case '\r':
			b.WriteString(`\r`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04X`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

func upsertCodexHookTrustBlocks(content string, entries []codexHookTrustEntry, env envscan.Environment) string {
	eol := detectLineEnding(content)
	updated := content
	for _, entry := range entries {
		blockText := buildHookTrustBlock(entry, eol)
		blocks := scanTOMLTableBlocks(updated)
		var matches []tomlTableBlock
		for _, b := range blocks {
			if !b.isArray && len(b.segments) == 3 &&
				b.segments[0] == "hooks" && b.segments[1] == "state" &&
				codexTrustKeysEqual(b.segments[2], entry.Key, env) {
				matches = append(matches, b)
			}
		}
		if len(matches) == 0 {
			updated = appendTOMLBlock(updated, blockText, eol)
			continue
		}
		// Preserve trailing gap from the last contiguous matching block.
		kept := matches[0]
		for _, m := range matches[1:] {
			if m.start != kept.end {
				break
			}
			kept = m
		}
		sep := extractTrailingNewlines(updated[kept.start:kept.end], eol)

		var b strings.Builder
		b.Grow(len(updated) + len(blockText))
		cursor := 0
		for i, m := range matches {
			b.WriteString(updated[cursor:m.start])
			if i == 0 {
				b.WriteString(blockText)
				b.WriteString(sep)
			}
			cursor = m.end
		}
		b.WriteString(updated[cursor:])
		updated = b.String()
	}
	return updated
}

func removeCodexHookTrustBlocks(content string, keys []string, env envscan.Environment) string {
	if len(keys) == 0 || content == "" {
		return content
	}
	blocks := scanTOMLTableBlocks(content)
	var remove []tomlTableBlock
	for _, b := range blocks {
		if b.isArray || len(b.segments) != 3 || b.segments[0] != "hooks" || b.segments[1] != "state" {
			continue
		}
		for _, k := range keys {
			if codexTrustKeysEqual(b.segments[2], k, env) {
				remove = append(remove, b)
				break
			}
		}
	}
	if len(remove) == 0 {
		return content
	}
	var out strings.Builder
	out.Grow(len(content))
	cursor := 0
	for _, r := range remove {
		out.WriteString(content[cursor:r.start])
		cursor = r.end
	}
	out.WriteString(content[cursor:])
	res := out.String()
	// Trim redundant trailing blank lines left behind if removed blocks were at EOF.
	eol := detectLineEnding(content)
	for strings.HasSuffix(res, eol+eol) && !strings.HasSuffix(content, eol+eol) {
		res = strings.TrimSuffix(res, eol)
	}
	if strings.TrimSpace(res) == "" {
		return ""
	}
	return res
}

func buildHookTrustBlock(entry codexHookTrustEntry, eol string) string {
	return fmt.Sprintf(
		"[hooks.state.%s]%senabled = %t%strusted_hash = \"%s\"",
		formatTOMLTableKey(entry.Key),
		eol,
		entry.Enabled,
		eol,
		escapeTOMLBasicString(entry.TrustedHash),
	)
}

func appendTOMLBlock(existing, block, eol string) string {
	if existing == "" {
		return block + eol
	}
	var sep string
	switch {
	case strings.HasSuffix(existing, eol+eol):
		sep = ""
	case strings.HasSuffix(existing, eol):
		sep = eol
	default:
		sep = eol + eol
	}
	return existing + sep + block + eol
}

func extractTrailingNewlines(block, eol string) string {
	trimmedLen := len(strings.TrimRight(block, " \t\r\n"))
	tail := block[trimmedLen:]
	if strings.Contains(tail, "\n") {
		return tail
	}
	return eol
}

func detectLineEnding(s string) string {
	if strings.Contains(s, "\r\n") {
		return "\r\n"
	}
	return "\n"
}

func stripUTF8BOM(s string) string {
	if strings.HasPrefix(s, "\xef\xbb\xbf") {
		return s[3:]
	}
	return s
}

func parseTOMLDocument(src string) (map[string]any, error) {
	if strings.TrimSpace(src) == "" {
		return map[string]any{}, nil
	}
	if !utf8.ValidString(src) {
		return nil, fmt.Errorf("invalid UTF-8")
	}
	var doc map[string]any
	if _, err := toml.Decode(src, &doc); err != nil {
		return nil, err
	}
	if doc == nil {
		doc = map[string]any{}
	}
	return doc, nil
}

// JSON marshaling & atomic file I/O with first-write .pre_agent_deck backup.

func marshalCompactJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func marshalPrettyJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func captureHookFileSnapshot(targetPath string) (hookFileSnapshot, error) {
	snap := hookFileSnapshot{path: targetPath, perm: 0o600}
	info, err := os.Stat(targetPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return snap, nil
		}
		return snap, err
	}
	snap.existed = true
	if mode := info.Mode().Perm(); mode != 0 {
		snap.perm = mode
	}
	data, err := os.ReadFile(targetPath)
	if err != nil {
		return snap, err
	}
	snap.data = data
	return snap, nil
}

func restoreHookFileSnapshot(snap hookFileSnapshot) {
	if snap.existed {
		_ = writeFileAtomic(snap.path, snap.data, snap.perm)
	} else {
		_ = os.Remove(snap.path)
	}
}

func commitHookWrites(ops []hookWriteOp) error {
	return commitHookWritesWith(ops, atomicWriteWithBackup)
}

func commitHookWritesWith(ops []hookWriteOp, writeFn func(string, []byte, os.FileMode) error) error {
	committed := make([]hookFileSnapshot, 0, len(ops))
	for _, op := range ops {
		if !op.changed {
			continue
		}
		if err := writeFn(op.snap.path, op.data, op.perm); err != nil {
			for i := len(committed) - 1; i >= 0; i-- {
				restoreHookFileSnapshot(committed[i])
			}
			return err
		}
		committed = append(committed, op.snap)
	}
	return nil
}

func nextTimestampedBackupPath(targetPath string, now time.Time) string {
	base := targetPath + ".bak." + now.Format("20060102_150405")
	if _, err := os.Stat(base); errors.Is(err, os.ErrNotExist) {
		return base
	}
	for i := 1; i < 1000; i++ {
		cand := fmt.Sprintf("%s.%d", base, i)
		if _, err := os.Stat(cand); errors.Is(err, os.ErrNotExist) {
			return cand
		}
	}
	return fmt.Sprintf("%s.%d", base, now.UnixNano())
}

func atomicWriteWithBackup(targetPath string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("agentrpc: create directory %s: %w", dir, err)
	}

	if oldBytes, err := os.ReadFile(targetPath); err == nil {
		if bytes.Equal(oldBytes, data) {
			return nil
		}
		backupPath := targetPath + hookBackupSuffix
		if _, statErr := os.Stat(backupPath); errors.Is(statErr, os.ErrNotExist) {
			if berr := writeFileAtomic(backupPath, oldBytes, perm); berr != nil {
				return fmt.Errorf("agentrpc: write backup %s: %w", backupPath, berr)
			}
		} else if statErr != nil {
			return fmt.Errorf("agentrpc: stat backup %s: %w", backupPath, statErr)
		}

		tsBackupPath := nextTimestampedBackupPath(targetPath, time.Now())
		if berr := writeFileAtomic(tsBackupPath, oldBytes, perm); berr != nil {
			return fmt.Errorf("agentrpc: write timestamped backup %s: %w", tsBackupPath, berr)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("agentrpc: read existing file %s: %w", targetPath, err)
	}

	return writeFileAtomic(targetPath, data, perm)
}

func writeFileAtomic(targetPath string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(targetPath)
	tmp, err := os.CreateTemp(dir, ".agent_deck_hook_*")
	if err != nil {
		return fmt.Errorf("agentrpc: create temp file in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("agentrpc: write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("agentrpc: sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("agentrpc: close temp file: %w", err)
	}
	_ = os.Chmod(tmpPath, perm)

	if err := os.Rename(tmpPath, targetPath); err != nil {
		return fmt.Errorf("agentrpc: atomic rename %s: %w", targetPath, err)
	}
	cleanup = false
	return nil
}
