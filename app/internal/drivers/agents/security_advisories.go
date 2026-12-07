package registry

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/kit/devnet"
)

const (
	maxAdvisoryFeedBytes = 512 * 1024
	advisoryCacheTTL     = 6 * time.Hour
)

// SecurityAdvisory defines a known CVE affected version range for an AI Agent.
type SecurityAdvisory struct {
	AgentID            string   `json:"agentId"`
	MinAffectedVersion string   `json:"minAffectedVersion,omitempty"` // optional inclusive lower bound (>=)
	MinSafeVersion     string   `json:"minSafeVersion"`               // exclusive upper bound (<)
	CVEs               []string `json:"cves"`
	Severity           string   `json:"severity"` // critical | high | medium | low
	Summary            string   `json:"summary"`
	ReferenceURL       string   `json:"referenceUrl,omitempty"`
}

// SecurityAdvisoryMatch reports that an installed Agent version falls below a known CVE safe floor.
type SecurityAdvisoryMatch struct {
	Matched          bool     `json:"matched"`
	AgentID          string   `json:"agentId"`
	InstalledVersion string   `json:"installedVersion"`
	MinSafeVersion   string   `json:"minSafeVersion"`
	CVEs             []string `json:"cves"`
	Severity         string   `json:"severity"`
	Summary          string   `json:"summary"`
	ReferenceURL     string   `json:"referenceUrl,omitempty"`
}

type advisoryFeedPayload struct {
	Version    int                `json:"version"`
	UpdatedAt  string             `json:"updatedAt,omitempty"`
	SHA256     string             `json:"sha256,omitempty"`
	Advisories []SecurityAdvisory `json:"advisories"`
}

type advisoryDiskCache struct {
	FeedURL    string             `json:"feedUrl"`
	ETag       string             `json:"etag,omitempty"`
	FetchedAt  time.Time          `json:"fetchedAt"`
	Advisories []SecurityAdvisory `json:"advisories"`
}

var (
	advisoryMemMu    sync.RWMutex
	advisoryMemURL   string
	advisoryMemAt    time.Time
	advisoryMemItems []SecurityAdvisory
)

// BuiltinSecurityAdvisories returns the curated offline baseline of CVE version ranges aligned
// with official CVEProject/cvelistV5 CNA records.
func BuiltinSecurityAdvisories() []SecurityAdvisory {
	return []SecurityAdvisory{
		{
			AgentID:        "gemini",
			MinSafeVersion: "0.39.1",
			CVEs:           []string{"CVE-2026-12537"},
			Severity:       "critical",
			Summary:        "Pre-sandbox OS command injection via repository .gemini/.env (CVSS 10.0)",
			ReferenceURL:   "https://github.com/google-gemini/gemini-cli/releases",
		},
		{
			AgentID:        "claude",
			MinSafeVersion: "1.0.111",
			CVEs:           []string{"CVE-2025-59536"},
			Severity:       "high",
			Summary:        "Code injection before startup trust dialog confirmation in untrusted repositories (CVSS 8.7)",
			ReferenceURL:   "https://github.com/anthropics/claude-code/security/advisories/GHSA-4fgq-fpq9-mr3g",
		},
		{
			AgentID:        "claude",
			MinSafeVersion: "2.0.65",
			CVEs:           []string{"CVE-2026-21852"},
			Severity:       "medium",
			Summary:        "Malicious repository ANTHROPIC_BASE_URL override leaks API credentials before trust prompt (CVSS 5.3)",
			ReferenceURL:   "https://github.com/anthropics/claude-code/security/advisories/GHSA-jh7p-qr78-84p7",
		},
		{
			AgentID:            "claude",
			MinAffectedVersion: "0.2.54",
			MinSafeVersion:     "2.1.163",
			CVEs:               []string{"CVE-2026-54316"},
			Severity:           "medium",
			Summary:            "Out-of-band data exfiltration via pre-approved WebFetch domain (CVSS 6.0)",
			ReferenceURL:       "https://github.com/anthropics/claude-code/security/advisories/GHSA-fg94-h982-f3mm",
		},
		{
			AgentID:        "cursor",
			MinSafeVersion: "1.3.0",
			CVEs:           []string{"CVE-2025-54136"},
			Severity:       "high",
			Summary:        "Modification of trusted MCP server definitions bypasses manual re-approval (CVSS 7.2)",
			ReferenceURL:   "https://github.com/cursor/cursor/security/advisories/GHSA-24mc-g4xr-4395",
		},
	}
}

// EvaluateSecurityAdvisory checks whether installedVer falls within any known CVE affected range.
func EvaluateSecurityAdvisory(agentID, installedVer string, advisories []SecurityAdvisory) SecurityAdvisoryMatch {
	id := strings.ToLower(strings.TrimSpace(agentID))
	ver := ExtractAgentSemVer(installedVer)
	if id == "" || ver == "" {
		return SecurityAdvisoryMatch{}
	}
	if len(advisories) == 0 {
		advisories = BuiltinSecurityAdvisories()
	}
	var best SecurityAdvisoryMatch
	for _, adv := range advisories {
		if !strings.EqualFold(strings.TrimSpace(adv.AgentID), id) {
			continue
		}
		floor := ExtractAgentSemVer(adv.MinSafeVersion)
		if floor == "" {
			continue
		}
		cmp, ok := CompareAgentVersions(ver, floor)
		if !ok || cmp >= 0 {
			continue
		}
		if minAff := ExtractAgentSemVer(adv.MinAffectedVersion); minAff != "" {
			cmpLo, okLo := CompareAgentVersions(ver, minAff)
			if !okLo || cmpLo < 0 {
				continue
			}
		}
		sev := normalizeAdvisorySeverity(adv.Severity)
		if !best.Matched {
			best = SecurityAdvisoryMatch{
				Matched:          true,
				AgentID:          id,
				InstalledVersion: ver,
				MinSafeVersion:   floor,
				CVEs:             append([]string(nil), adv.CVEs...),
				Severity:         sev,
				Summary:          strings.TrimSpace(adv.Summary),
				ReferenceURL:     strings.TrimSpace(adv.ReferenceURL),
			}
			continue
		}
		// Merge multiple matching advisories for the same Agent, taking the highest safe floor and highest severity.
		if c2, ok2 := CompareAgentVersions(best.MinSafeVersion, floor); ok2 && c2 < 0 {
			best.MinSafeVersion = floor
		}
		if advisorySeverityRank(sev) > advisorySeverityRank(best.Severity) {
			best.Severity = sev
			if strings.TrimSpace(adv.Summary) != "" {
				best.Summary = strings.TrimSpace(adv.Summary)
			}
			if strings.TrimSpace(adv.ReferenceURL) != "" {
				best.ReferenceURL = strings.TrimSpace(adv.ReferenceURL)
			}
		}
		for _, cve := range adv.CVEs {
			if !containsString(best.CVEs, cve) {
				best.CVEs = append(best.CVEs, cve)
			}
		}
	}
	return best
}

// LoadEffectiveSecurityAdvisories returns merged builtin + optional remote-subscribed CVE advisories.
// When feedURL is empty or unreachable, it falls back seamlessly to BuiltinSecurityAdvisories.
func LoadEffectiveSecurityAdvisories(ctx context.Context, feedURL, cachePath string, client *http.Client) []SecurityAdvisory {
	builtin := BuiltinSecurityAdvisories()
	feed := strings.TrimSpace(feedURL)
	if feed == "" {
		return builtin
	}

	advisoryMemMu.RLock()
	if advisoryMemURL == feed && time.Since(advisoryMemAt) < advisoryCacheTTL && len(advisoryMemItems) > 0 {
		cached := append([]SecurityAdvisory(nil), advisoryMemItems...)
		advisoryMemMu.RUnlock()
		return mergeSecurityAdvisories(builtin, cached)
	}
	advisoryMemMu.RUnlock()

	disk := loadAdvisoryDiskCache(cachePath)
	if disk != nil && disk.FeedURL == feed && time.Since(disk.FetchedAt) < advisoryCacheTTL && len(disk.Advisories) > 0 {
		rememberAdvisories(feed, disk.Advisories)
		return mergeSecurityAdvisories(builtin, disk.Advisories)
	}

	if !isAllowedAdvisoryFeedURL(feed) {
		if disk != nil && len(disk.Advisories) > 0 {
			return mergeSecurityAdvisories(builtin, disk.Advisories)
		}
		return builtin
	}

	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
	}
	if client == nil {
		client = &http.Client{
			Timeout:   6 * time.Second,
			Transport: devnet.WrapTransport(devnet.SourceUpdater, http.DefaultTransport),
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feed, nil)
	if err != nil {
		return mergeDiskFallback(builtin, disk)
	}
	req.Header.Set("Accept", "application/json")
	if disk != nil && disk.FeedURL == feed && strings.TrimSpace(disk.ETag) != "" {
		req.Header.Set("If-None-Match", disk.ETag)
	}
	resp, err := client.Do(req)
	if err != nil {
		return mergeDiskFallback(builtin, disk)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotModified && disk != nil && len(disk.Advisories) > 0 {
		disk.FetchedAt = time.Now().UTC()
		saveAdvisoryDiskCache(cachePath, disk)
		rememberAdvisories(feed, disk.Advisories)
		return mergeSecurityAdvisories(builtin, disk.Advisories)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return mergeDiskFallback(builtin, disk)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAdvisoryFeedBytes))
	if err != nil || len(raw) == 0 {
		return mergeDiskFallback(builtin, disk)
	}
	var payload advisoryFeedPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return mergeDiskFallback(builtin, disk)
	}
	if strings.TrimSpace(payload.SHA256) != "" {
		// Verify canonical SHA256 over the advisories JSON array when declared.
		if arrBytes, merr := json.Marshal(payload.Advisories); merr == nil {
			sum := sha256.Sum256(arrBytes)
			if !strings.EqualFold(strings.TrimSpace(payload.SHA256), hex.EncodeToString(sum[:])) {
				return mergeDiskFallback(builtin, disk)
			}
		}
	}
	valid := sanitizeAdvisories(payload.Advisories)
	if len(valid) == 0 {
		return mergeDiskFallback(builtin, disk)
	}
	nextDisk := &advisoryDiskCache{
		FeedURL:    feed,
		ETag:       strings.TrimSpace(resp.Header.Get("ETag")),
		FetchedAt:  time.Now().UTC(),
		Advisories: valid,
	}
	saveAdvisoryDiskCache(cachePath, nextDisk)
	rememberAdvisories(feed, valid)
	return mergeSecurityAdvisories(builtin, valid)
}

func isAllowedAdvisoryFeedURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	if strings.EqualFold(u.Scheme, "https") && strings.TrimSpace(u.Hostname()) != "" {
		return true
	}
	if strings.EqualFold(u.Scheme, "http") {
		h := strings.ToLower(strings.TrimSpace(u.Hostname()))
		return h == "127.0.0.1" || h == "localhost" || h == "::1"
	}
	return false
}

func sanitizeAdvisories(in []SecurityAdvisory) []SecurityAdvisory {
	out := make([]SecurityAdvisory, 0, len(in))
	for _, adv := range in {
		id := strings.ToLower(strings.TrimSpace(adv.AgentID))
		floor := ExtractAgentSemVer(adv.MinSafeVersion)
		if id == "" || floor == "" {
			continue
		}
		out = append(out, SecurityAdvisory{
			AgentID:            id,
			MinAffectedVersion: ExtractAgentSemVer(adv.MinAffectedVersion),
			MinSafeVersion:     floor,
			CVEs:               adv.CVEs,
			Severity:           normalizeAdvisorySeverity(adv.Severity),
			Summary:            strings.TrimSpace(adv.Summary),
			ReferenceURL:       strings.TrimSpace(adv.ReferenceURL),
		})
	}
	return out
}

func mergeSecurityAdvisories(builtin, remote []SecurityAdvisory) []SecurityAdvisory {
	out := make([]SecurityAdvisory, 0, len(builtin)+len(remote))
	out = append(out, builtin...)
	out = append(out, remote...)
	return out
}

func mergeDiskFallback(builtin []SecurityAdvisory, disk *advisoryDiskCache) []SecurityAdvisory {
	if disk != nil && len(disk.Advisories) > 0 {
		return mergeSecurityAdvisories(builtin, disk.Advisories)
	}
	return builtin
}

func rememberAdvisories(feed string, items []SecurityAdvisory) {
	advisoryMemMu.Lock()
	advisoryMemURL = feed
	advisoryMemAt = time.Now()
	advisoryMemItems = append([]SecurityAdvisory(nil), items...)
	advisoryMemMu.Unlock()
}

func loadAdvisoryDiskCache(path string) *advisoryDiskCache {
	clean := strings.TrimSpace(path)
	if clean == "" {
		return nil
	}
	raw, err := os.ReadFile(clean)
	if err != nil || len(raw) == 0 {
		return nil
	}
	var c advisoryDiskCache
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil
	}
	return &c
}

func saveAdvisoryDiskCache(path string, c *advisoryDiskCache) {
	clean := strings.TrimSpace(path)
	if clean == "" || c == nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(clean), 0o755)
	if raw, err := json.MarshalIndent(c, "", "  "); err == nil {
		_ = appcfg.AtomicWriteFile(clean, append(raw, '\n'), 0o644)
	}
}

func normalizeAdvisorySeverity(sev string) string {
	switch strings.ToLower(strings.TrimSpace(sev)) {
	case "critical":
		return "critical"
	case "high":
		return "high"
	case "medium":
		return "medium"
	case "low":
		return "low"
	default:
		return "high"
	}
}

func advisorySeverityRank(sev string) int {
	switch normalizeAdvisorySeverity(sev) {
	case "critical":
		return 4
	case "high":
		return 3
	case "medium":
		return 2
	case "low":
		return 1
	default:
		return 0
	}
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if strings.EqualFold(strings.TrimSpace(s), strings.TrimSpace(target)) {
			return true
		}
	}
	return false
}
