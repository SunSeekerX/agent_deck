package model

import (
	"sort"
	"strings"
	"sync"
	"time"
)

// RuleFile represents an Agent global prompt or rules file in a target environment.
type RuleFile struct {
	ID        string    `json:"id"`
	AgentID   string    `json:"agentId"`
	AgentName string    `json:"agentName"`
	EnvID     string    `json:"envId"`
	EnvLabel  string    `json:"envLabel"`
	Title     string    `json:"title"`
	Path      string    `json:"path"`
	Exists    bool      `json:"exists"`
	Size      int64     `json:"size"`
	ModTime   time.Time `json:"modTime"`
	Content   string    `json:"content"`
}

// SkillEntry describes a discovered skill directory and its SKILL.md metadata.
type SkillEntry struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	AgentID     string    `json:"agentId"`
	AgentName   string    `json:"agentName"`
	EnvID       string    `json:"envId"`
	EnvLabel    string    `json:"envLabel"`
	DirPath     string    `json:"dirPath"`
	SkillMDPath string    `json:"skillMdPath"`
	Content     string    `json:"content"`
	ModTime     time.Time `json:"modTime"`
	ReadOnly    bool      `json:"readOnly"`
}

// BundleContributor allows a domain module to participate in encrypted sync bundle export/import without horizontal imports.
type BundleContributor interface {
	ID() string
	Export(dataDir string) (any, error)
	Import(dataDir string, payload any) error
}

var (
	bundleContribMu       sync.RWMutex
	bundleContribRegistry = map[string]BundleContributor{}
)

// RegisterBundleContributor registers a domain bundle contributor keyed by its ID.
func RegisterBundleContributor(c BundleContributor) {
	if c == nil {
		return
	}
	id := strings.TrimSpace(c.ID())
	if id == "" {
		return
	}
	bundleContribMu.Lock()
	bundleContribRegistry[id] = c
	bundleContribMu.Unlock()
}

// BundleContributors returns all registered bundle contributors sorted by ID.
func BundleContributors() []BundleContributor {
	bundleContribMu.RLock()
	ids := make([]string, 0, len(bundleContribRegistry))
	for id := range bundleContribRegistry {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]BundleContributor, 0, len(ids))
	for _, id := range ids {
		out = append(out, bundleContribRegistry[id])
	}
	bundleContribMu.RUnlock()
	return out
}
