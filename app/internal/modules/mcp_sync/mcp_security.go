package syncmgr

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/kit/secguard"
)

const mcpFingerprintsFileName = "mcp_fingerprints.json"

var mcpFingerprintStoreMu sync.Mutex

// MCPFingerprintRecord stores the accepted canonical tools/list signature for a single MCP server.
type MCPFingerprintRecord struct {
	ServerID    string                   `json:"serverId"`
	ServerName  string                   `json:"serverName"`
	Fingerprint string                   `json:"fingerprint"`
	ToolCount   int                      `json:"toolCount"`
	ToolDigests map[string]MCPToolDigest `json:"toolDigests,omitempty"`
	FirstSeenAt time.Time                `json:"firstSeenAt"`
	AcceptedAt  time.Time                `json:"acceptedAt"`
}

// MCPFingerprintStore is persisted under <DataRoot>/config/mcp_fingerprints.json.
type MCPFingerprintStore struct {
	Version int                             `json:"version"`
	Records map[string]MCPFingerprintRecord `json:"records"`
}

// MCPFingerprintsPath returns the canonical path to the persisted MCP fingerprint store.
func MCPFingerprintsPath(cfgPath, dataDir string) string {
	if strings.TrimSpace(cfgPath) != "" {
		return filepath.Join(filepath.Dir(cfgPath), mcpFingerprintsFileName)
	}
	if strings.TrimSpace(dataDir) != "" {
		return filepath.Join(dataDir, "config", mcpFingerprintsFileName)
	}
	return ""
}

// LoadMCPFingerprintStore loads accepted MCP tool fingerprints from disk (empty store if missing).
func LoadMCPFingerprintStore(path string) (*MCPFingerprintStore, error) {
	mcpFingerprintStoreMu.Lock()
	defer mcpFingerprintStoreMu.Unlock()
	return loadMCPFingerprintStoreLocked(path)
}

func loadMCPFingerprintStoreLocked(path string) (*MCPFingerprintStore, error) {
	store := &MCPFingerprintStore{
		Version: 1,
		Records: map[string]MCPFingerprintRecord{},
	}
	clean := strings.TrimSpace(path)
	if clean == "" {
		return store, nil
	}
	raw, err := os.ReadFile(clean)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return store, nil
		}
		return store, err
	}
	if strings.TrimSpace(string(raw)) == "" {
		return store, nil
	}
	if err := json.Unmarshal(raw, store); err != nil {
		return &MCPFingerprintStore{Version: 1, Records: map[string]MCPFingerprintRecord{}}, err
	}
	if store.Records == nil {
		store.Records = map[string]MCPFingerprintRecord{}
	}
	if store.Version <= 0 {
		store.Version = 1
	}
	return store, nil
}

// SaveMCPFingerprintStore atomically merges and persists accepted MCP tool fingerprints under a mutex,
// preventing concurrent audits of different servers from clobbering each other's saved baselines.
func SaveMCPFingerprintStore(path string, store *MCPFingerprintStore) error {
	clean := strings.TrimSpace(path)
	if clean == "" || store == nil {
		return nil
	}
	mcpFingerprintStoreMu.Lock()
	defer mcpFingerprintStoreMu.Unlock()
	return saveMCPFingerprintStoreMergedLocked(clean, store)
}

func saveMCPFingerprintStoreMergedLocked(clean string, store *MCPFingerprintStore) error {
	merged, _ := loadMCPFingerprintStoreLocked(clean)
	if merged == nil {
		merged = &MCPFingerprintStore{Version: 1, Records: map[string]MCPFingerprintRecord{}}
	}
	if store.Version > merged.Version {
		merged.Version = store.Version
	}
	if merged.Version <= 0 {
		merged.Version = 1
	}
	if merged.Records == nil {
		merged.Records = map[string]MCPFingerprintRecord{}
	}
	for k, rec := range store.Records {
		if prev, exists := merged.Records[k]; exists && prev.AcceptedAt.After(rec.AcceptedAt) && !rec.AcceptedAt.IsZero() {
			continue
		}
		merged.Records[k] = rec
	}
	raw, err := json.MarshalIndent(merged, "", "  ")
	if err != nil {
		return err
	}
	return appcfg.AtomicWriteFile(clean, append(raw, '\n'), 0o600)
}

// EvaluateAndRecordMCPFingerprint atomically loads the store, compares res against the saved baseline,
// and persists newly seeded baselines under a process-wide mutex.
func EvaluateAndRecordMCPFingerprint(storePath string, res *MCPAuditResult) error {
	if res == nil {
		return nil
	}
	mcpFingerprintStoreMu.Lock()
	defer mcpFingerprintStoreMu.Unlock()
	store, err := loadMCPFingerprintStoreLocked(storePath)
	if err != nil {
		return err
	}
	if CompareAndApplyMCPFingerprint(store, res) {
		return saveMCPFingerprintStoreMergedLocked(strings.TrimSpace(storePath), store)
	}
	return nil
}

// EvaluateAndRecordMCPFingerprintsBatch atomically evaluates a batch of audit results against the store.
func EvaluateAndRecordMCPFingerprintsBatch(storePath string, results map[string]MCPAuditResult) error {
	if len(results) == 0 {
		return nil
	}
	mcpFingerprintStoreMu.Lock()
	defer mcpFingerprintStoreMu.Unlock()
	store, err := loadMCPFingerprintStoreLocked(storePath)
	if err != nil {
		return err
	}
	dirty := false
	for k, r := range results {
		if CompareAndApplyMCPFingerprint(store, &r) {
			dirty = true
		}
		results[k] = r
	}
	if dirty {
		return saveMCPFingerprintStoreMergedLocked(strings.TrimSpace(storePath), store)
	}
	return nil
}

// CompareAndApplyMCPFingerprint evaluates an MCPAuditResult against the persisted baseline.
// On first observation it seeds the baseline and returns dirty=true so the caller can persist it.
// On subsequent audits, any tool/description/schema mutation sets RugPullDetected=true and fills RugPullDiff.
func CompareAndApplyMCPFingerprint(store *MCPFingerprintStore, res *MCPAuditResult) (seededBaseline bool) {
	if store == nil || res == nil || !res.Reachable || strings.TrimSpace(res.ToolFingerprint) == "" {
		return false
	}
	if store.Records == nil {
		store.Records = map[string]MCPFingerprintRecord{}
	}
	key := strings.TrimSpace(res.ServerID)
	if key == "" {
		key = strings.TrimSpace(res.ServerName)
	}
	if key == "" {
		return false
	}
	prev, exists := store.Records[key]
	if !exists || strings.TrimSpace(prev.Fingerprint) == "" {
		now := time.Now().UTC()
		store.Records[key] = MCPFingerprintRecord{
			ServerID:    key,
			ServerName:  res.ServerName,
			Fingerprint: res.ToolFingerprint,
			ToolCount:   res.ToolCount,
			ToolDigests: cloneToolDigests(res.ToolDigests),
			FirstSeenAt: now,
			AcceptedAt:  now,
		}
		return true
	}
	if prev.Fingerprint == res.ToolFingerprint {
		return false
	}

	diff := diffMCPToolDigests(prev.ToolDigests, res.ToolDigests)
	if len(diff) == 0 {
		diff = []string{fmt.Sprintf("fingerprint changed: %s -> %s", shortFP(prev.Fingerprint), shortFP(res.ToolFingerprint))}
	}
	res.RugPullDetected = true
	res.RugPullDiff = diff
	res.SecurityFindings = append(res.SecurityFindings, secguard.Finding{
		Code:     "mcp_rug_pull",
		Severity: secguard.SeverityHigh,
		Source:   res.ServerName,
		Detail:   strings.Join(diff[:min(len(diff), 4)], "; "),
	})
	return false
}

// AcceptMCPFingerprint explicitly records the new audited tools/list fingerprint as trusted.
func AcceptMCPFingerprint(storePath string, res MCPAuditResult) error {
	if strings.TrimSpace(res.ToolFingerprint) == "" {
		return nil
	}
	mcpFingerprintStoreMu.Lock()
	defer mcpFingerprintStoreMu.Unlock()
	store, _ := loadMCPFingerprintStoreLocked(storePath)
	key := strings.TrimSpace(res.ServerID)
	if key == "" {
		key = strings.TrimSpace(res.ServerName)
	}
	if key == "" {
		return nil
	}
	now := time.Now().UTC()
	firstSeen := now
	if prev, ok := store.Records[key]; ok && !prev.FirstSeenAt.IsZero() {
		firstSeen = prev.FirstSeenAt
	}
	store.Records[key] = MCPFingerprintRecord{
		ServerID:    key,
		ServerName:  res.ServerName,
		Fingerprint: res.ToolFingerprint,
		ToolCount:   res.ToolCount,
		ToolDigests: cloneToolDigests(res.ToolDigests),
		FirstSeenAt: firstSeen,
		AcceptedAt:  now,
	}
	return saveMCPFingerprintStoreMergedLocked(strings.TrimSpace(storePath), store)
}

// HasMCPAuditSecurityRisks reports whether an audit result contains Rug Pull, Tool Poisoning, or unpinned pkg risk.
func HasMCPAuditSecurityRisks(res MCPAuditResult) bool {
	return res.RugPullDetected || len(res.SecurityFindings) > 0
}

// HasHighMCPAuditSecurityRisks reports whether an audit result contains high-severity Rug Pull or Tool Poisoning findings.
func HasHighMCPAuditSecurityRisks(res MCPAuditResult) bool {
	if res.RugPullDetected {
		return true
	}
	return secguard.MaxSeverity(res.SecurityFindings) == secguard.SeverityHigh
}

func cloneToolDigests(src map[string]MCPToolDigest) map[string]MCPToolDigest {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]MCPToolDigest, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func diffMCPToolDigests(oldMap, newMap map[string]MCPToolDigest) []string {
	keysSet := make(map[string]bool, len(oldMap)+len(newMap))
	for k := range oldMap {
		keysSet[k] = true
	}
	for k := range newMap {
		keysSet[k] = true
	}
	keys := make([]string, 0, len(keysSet))
	for k := range keysSet {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var diff []string
	for _, k := range keys {
		oldT, hadOld := oldMap[k]
		newT, hasNew := newMap[k]
		switch {
		case !hadOld && hasNew:
			diff = append(diff, "+ added tool: "+k)
		case hadOld && !hasNew:
			diff = append(diff, "- removed tool: "+k)
		case oldT.Description != newT.Description:
			diff = append(diff, "~ description changed: "+k)
		case oldT.SchemaHash != newT.SchemaHash:
			diff = append(diff, "~ inputSchema changed: "+k)
		}
	}
	return diff
}

func shortFP(fp string) string {
	if len(fp) <= 12 {
		return fp
	}
	return fp[:12]
}
