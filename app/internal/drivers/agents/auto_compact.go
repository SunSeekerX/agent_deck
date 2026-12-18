package registry

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/drivers/agents/contract"
	"agent_deck/internal/kit/i18n"
)

const (
	agyMinAutoCompactTokens = 1024
	agyMaxAutoCompactTokens = 1048576
	agyCacheCliffTokens     = 750000
	codexMinCompactTokens   = 1000
	codexMaxCompactTokens   = 2000000

	autoCompactShellComment = "# AgentDeck: Antigravity CLI auto-compaction threshold"

	// AutoCompactWinEnvRollbackKind identifies Windows user-env rollback entries stored in ChangeRecord.Files.
	AutoCompactWinEnvRollbackKind = "auto_compact_win_env"
	autoCompactWinEnvSnapSuffix   = ".autocompact_env.json"
)

type autoCompactWinEnvSnapshot struct {
	Key     string `json:"key"`
	Existed bool   `json:"existed"`
	Value   string `json:"value"`
	RegType uint32 `json:"regType,omitempty"`
}

type winAutoCompactHooks struct {
	read  func(key string) autoCompactWinEnvSnapshot
	write func(autoCompactWinEnvSnapshot) error
}

var (
	autoCompactWinHooksMu sync.RWMutex
	autoCompactWinHooks   *winAutoCompactHooks

	autoCompactSyntaxCheckMu sync.RWMutex
	autoCompactSyntaxCheckFn = validateWSLShellSyntaxPlatform
)

func init() {
	appcfg.RegisterRollbackHandler(AutoCompactWinEnvRollbackKind, rollbackAutoCompactWinEnv, autoCompactWinEnvSnapSuffix)
}

// SetWindowsAutoCompactHooksForTest installs isolated Windows registry hooks in tests.
func SetWindowsAutoCompactHooksForTest(read func(key string) string, write func(key, value string) error) func() {
	return setWinStateHooks(&winAutoCompactHooks{
		read: func(key string) autoCompactWinEnvSnapshot {
			val := read(key)
			return autoCompactWinEnvSnapshot{Key: key, Value: val, Existed: val != "", RegType: 1}
		},
		write: func(state autoCompactWinEnvSnapshot) error {
			if !state.Existed {
				return write(state.Key, "")
			}
			return write(state.Key, state.Value)
		},
	})
}

func setWinStateHooks(hooks *winAutoCompactHooks) func() {
	autoCompactWinHooksMu.Lock()
	prev := autoCompactWinHooks
	autoCompactWinHooks = hooks
	autoCompactWinHooksMu.Unlock()
	return func() {
		autoCompactWinHooksMu.Lock()
		autoCompactWinHooks = prev
		autoCompactWinHooksMu.Unlock()
	}
}

func setAutoCompactSyntaxCheckHookForTest(fn func(env envscan.Environment, rcPath, originalContent, patchedContent string) error) func() {
	autoCompactSyntaxCheckMu.Lock()
	prev := autoCompactSyntaxCheckFn
	if fn == nil {
		autoCompactSyntaxCheckFn = validateWSLShellSyntaxPlatform
	} else {
		autoCompactSyntaxCheckFn = fn
	}
	autoCompactSyntaxCheckMu.Unlock()
	return func() {
		autoCompactSyntaxCheckMu.Lock()
		autoCompactSyntaxCheckFn = prev
		autoCompactSyntaxCheckMu.Unlock()
	}
}

func validateAutoCompactShellSyntax(env envscan.Environment, rcPath, originalContent, patchedContent string) error {
	autoCompactSyntaxCheckMu.RLock()
	fn := autoCompactSyntaxCheckFn
	autoCompactSyntaxCheckMu.RUnlock()
	return fn(env, rcPath, originalContent, patchedContent)
}

func winAutoCompactTargetPath(key string) string {
	return `HKCU\Environment\` + key
}

func readWinAutoCompactState(key string) (autoCompactWinEnvSnapshot, error) {
	autoCompactWinHooksMu.RLock()
	hooks := autoCompactWinHooks
	autoCompactWinHooksMu.RUnlock()
	if hooks != nil {
		return hooks.read(key), nil
	}
	existed, val, regType, err := readWindowsUserAutoCompactEnvState(key)
	if err != nil {
		return autoCompactWinEnvSnapshot{}, err
	}
	return autoCompactWinEnvSnapshot{Key: key, Existed: existed, Value: val, RegType: regType}, nil
}

func writeWinAutoCompactState(snap autoCompactWinEnvSnapshot) error {
	autoCompactWinHooksMu.RLock()
	hooks := autoCompactWinHooks
	autoCompactWinHooksMu.RUnlock()
	if hooks != nil {
		return hooks.write(snap)
	}
	return writeWindowsUserAutoCompactEnvState(snap.Key, snap.Existed, snap.Value, snap.RegType)
}

func createWindowsAutoCompactSnapshot(snapDir, agentID string, cur autoCompactWinEnvSnapshot, maxKeep int) (appcfg.SnapshotMeta, appcfg.RollbackFileEntry, error) {
	payload, err := json.MarshalIndent(cur, "", "  ")
	if err != nil {
		return appcfg.SnapshotMeta{}, appcfg.RollbackFileEntry{}, err
	}
	target := winAutoCompactTargetPath(cur.Key)
	meta, err := appcfg.CreateRawSnapshotBytes(snapDir, agentID, target, autoCompactWinEnvSnapSuffix, payload, maxKeep)
	if err != nil {
		return appcfg.SnapshotMeta{}, appcfg.RollbackFileEntry{}, err
	}
	entry := appcfg.RollbackFileEntry{
		TargetPath:    target,
		SnapshotPath:  meta.SnapPath,
		ExistedBefore: true,
		Kind:          AutoCompactWinEnvRollbackKind,
	}
	return meta, entry, nil
}

func rollbackAutoCompactWinEnv(snapDir, agentID string, entry appcfg.RollbackFileEntry, maxKeep int) (appcfg.RollbackFileEntry, error) {
	spec, ok := LookupAutoCompactSpec(agentID)
	if !ok || spec.StorageKind != contract.AutoCompactStorageEnv || entry.TargetPath != winAutoCompactTargetPath(spec.KeyName) {
		return appcfg.RollbackFileEntry{}, fmt.Errorf("invalid auto-compact rollback target")
	}
	raw, err := os.ReadFile(entry.SnapshotPath)
	if err != nil {
		return appcfg.RollbackFileEntry{}, fmt.Errorf("read auto-compact env snapshot: %w", err)
	}
	var target autoCompactWinEnvSnapshot
	if err := json.Unmarshal(raw, &target); err != nil {
		return appcfg.RollbackFileEntry{}, fmt.Errorf("parse auto-compact env snapshot: %w", err)
	}
	if target.Key != spec.KeyName || (target.RegType != 1 && target.RegType != 2) {
		return appcfg.RollbackFileEntry{}, fmt.Errorf("invalid auto-compact env snapshot")
	}
	cur, err := readWinAutoCompactState(target.Key)
	if err != nil {
		return appcfg.RollbackFileEntry{}, fmt.Errorf("read current auto-compact env before rollback: %w", err)
	}
	_, preEntry, err := createWindowsAutoCompactSnapshot(snapDir, agentID, cur, maxKeep)
	if err != nil {
		return appcfg.RollbackFileEntry{}, fmt.Errorf("snapshot current auto-compact env before rollback: %w", err)
	}
	if err := writeWinAutoCompactState(target); err != nil {
		return appcfg.RollbackFileEntry{}, err
	}
	return preEntry, nil
}

// LookupAutoCompactSpec returns the registered auto-compaction specification for an agent.
func LookupAutoCompactSpec(agentID string) (contract.AutoCompactSpec, bool) {
	return contract.DefaultRegistry.LookupAutoCompactSpec(agentID)
}

// NormalizeAutoCompactValue validates and canonicalizes an auto-compaction threshold string.
// An empty string clears the override and reverts to the agent's official default.
func NormalizeAutoCompactValue(spec contract.AutoCompactSpec, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	switch spec.FormatKind {
	case "agy_override":
		return normalizeAGYAutoCompactValue(trimmed)
	case "percent_int":
		return normalizePercentIntValue(trimmed)
	case "tokens_int":
		return normalizeTokensIntValue(trimmed)
	default:
		return trimmed, nil
	}
}

func normalizeAGYAutoCompactValue(raw string) (string, error) {
	if strings.HasSuffix(raw, "%") {
		numStr := strings.TrimSpace(strings.TrimSuffix(raw, "%"))
		n, err := strconv.Atoi(numStr)
		if err != nil || n < 1 || n > 99 {
			return "", i18n.NewError("t_err_auto_compact_invalid_agy", "Invalid auto-compaction threshold. Use a token count (e.g. 650000), K/M shorthand (e.g. 650K), or 1%–99%.", nil, nil)
		}
		return strconv.Itoa(n) + "%", nil
	}
	upper := strings.ToUpper(raw)
	if strings.HasSuffix(upper, "K") || strings.HasSuffix(upper, "M") {
		unit := upper[len(upper)-1]
		numStr := strings.TrimSpace(upper[:len(upper)-1])
		v, err := strconv.ParseFloat(numStr, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
			return "", i18n.NewError("t_err_auto_compact_invalid_agy", "Invalid auto-compaction threshold. Use a token count (e.g. 650000), K/M shorthand (e.g. 650K), or 1%–99%.", nil, nil)
		}
		mult := 1000.0
		if unit == 'M' {
			mult = 1000000.0
		}
		tokens := math.Round(v * mult)
		if tokens < agyMinAutoCompactTokens || tokens > agyMaxAutoCompactTokens {
			return "", i18n.NewError("t_err_auto_compact_invalid_agy", "Invalid auto-compaction threshold. Use a token count (e.g. 650000), K/M shorthand (e.g. 650K), or 1%–99%.", nil, nil)
		}
		return numStr + string(unit), nil
	}
	tokens, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || tokens < agyMinAutoCompactTokens || tokens > agyMaxAutoCompactTokens {
		return "", i18n.NewError("t_err_auto_compact_invalid_agy", "Invalid auto-compaction threshold. Use a token count (e.g. 650000), K/M shorthand (e.g. 650K), or 1%–99%.", nil, nil)
	}
	return strconv.FormatInt(tokens, 10), nil
}

func normalizePercentIntValue(raw string) (string, error) {
	numStr := strings.TrimSpace(strings.TrimSuffix(raw, "%"))
	n, err := strconv.Atoi(numStr)
	if err != nil || n < 1 || n > 100 {
		return "", i18n.NewError("t_err_auto_compact_invalid_percent", "Invalid percentage. Enter a whole number between 1 and 100.", nil, nil)
	}
	return strconv.Itoa(n), nil
}

func normalizeTokensIntValue(raw string) (string, error) {
	upper := strings.ToUpper(raw)
	var tokens int64
	if strings.HasSuffix(upper, "K") || strings.HasSuffix(upper, "M") {
		unit := upper[len(upper)-1]
		numStr := strings.TrimSpace(upper[:len(upper)-1])
		v, err := strconv.ParseFloat(numStr, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
			return "", i18n.NewError("t_err_auto_compact_invalid_tokens", "Invalid token limit. Enter an integer between 1000 and 2000000 (or shorthand like 180K).", nil, nil)
		}
		mult := 1000.0
		if unit == 'M' {
			mult = 1000000.0
		}
		tokens = int64(math.Round(v * mult))
	} else {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return "", i18n.NewError("t_err_auto_compact_invalid_tokens", "Invalid token limit. Enter an integer between 1000 and 2000000 (or shorthand like 180K).", nil, nil)
		}
		tokens = parsed
	}
	if tokens < codexMinCompactTokens || tokens > codexMaxCompactTokens {
		return "", i18n.NewError("t_err_auto_compact_invalid_tokens", "Invalid token limit. Enter an integer between 1000 and 2000000 (or shorthand like 180K).", nil, nil)
	}
	return strconv.FormatInt(tokens, 10), nil
}

// AutoCompactCacheCliffWarning reports whether an Antigravity CLI threshold reaches
// or exceeds the ~750K warning band (~72% of a 1,048,576-token window) ahead of the
// ~774K prompt-cache invalidation cliff observed on Gemini 4 Neon (XHigh).
func AutoCompactCacheCliffWarning(spec contract.AutoCompactSpec, raw string) bool {
	if spec.FormatKind != "agy_override" {
		return false
	}
	norm, err := NormalizeAutoCompactValue(spec, raw)
	if err != nil || norm == "" {
		return false
	}
	if strings.HasSuffix(norm, "%") {
		n, err := strconv.Atoi(strings.TrimSuffix(norm, "%"))
		if err != nil {
			return false
		}
		estimatedTokens := math.Round(float64(n) / 100.0 * float64(agyMaxAutoCompactTokens))
		return estimatedTokens >= agyCacheCliffTokens
	}
	upper := strings.ToUpper(norm)
	if strings.HasSuffix(upper, "K") {
		v, err := strconv.ParseFloat(strings.TrimSuffix(upper, "K"), 64)
		return err == nil && math.Round(v*1000) >= agyCacheCliffTokens
	}
	if strings.HasSuffix(upper, "M") {
		v, err := strconv.ParseFloat(strings.TrimSuffix(upper, "M"), 64)
		return err == nil && math.Round(v*1000000) >= agyCacheCliffTokens
	}
	n, err := strconv.ParseInt(norm, 10, 64)
	return err == nil && n >= agyCacheCliffTokens
}

// AutoCompactPresetMatches reports whether a raw threshold value matches a preset value.
func AutoCompactPresetMatches(spec contract.AutoCompactSpec, currentRaw, presetVal string) bool {
	curTrim := strings.TrimSpace(currentRaw)
	preTrim := strings.TrimSpace(presetVal)
	if curTrim == "" && preTrim == "" {
		return true
	}
	if curTrim == "" || preTrim == "" {
		return false
	}
	curNorm, err1 := NormalizeAutoCompactValue(spec, curTrim)
	preNorm, err2 := NormalizeAutoCompactValue(spec, preTrim)
	if err1 != nil || err2 != nil {
		return strings.EqualFold(curTrim, preTrim)
	}
	return strings.EqualFold(curNorm, preNorm)
}

// ReadAutoCompactEnvChecked reads an environment-backed auto-compaction variable and surfaces IO/permission errors.
func ReadAutoCompactEnvChecked(env envscan.Environment, key string) (string, error) {
	key = strings.TrimSpace(key)
	if key == "" || env.Kind == envscan.KindSSH {
		return "", nil
	}
	if env.Kind == envscan.KindWindows || env.Kind == "" {
		state, err := readWinAutoCompactState(key)
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(state.Value), nil
	}
	return shellAutoCompactValue(env, key, nil)
}

// ReadAutoCompactEnv reads an environment-backed auto-compaction variable (best-effort for discovery scans).
func ReadAutoCompactEnv(env envscan.Environment, key string) string {
	val, err := ReadAutoCompactEnvChecked(env, key)
	if err != nil {
		return ""
	}
	return val
}
