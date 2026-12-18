package contract

import (
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

// Registry manages registered agent drivers and provides thread-safe capability lookups.
type Registry struct {
	mu                sync.RWMutex
	drivers           map[string]AgentDriver
	aliases           map[string]string
	order             []string
	quickstartTargets map[string]QuickstartCapability
	version           atomic.Uint64
}

// DefaultRegistry is the global agent driver registry populated by driver subpackages.
var DefaultRegistry = NewRegistry()

// NewRegistry creates an empty, thread-safe driver registry.
func NewRegistry() *Registry {
	return &Registry{
		drivers:           make(map[string]AgentDriver),
		aliases:           make(map[string]string),
		quickstartTargets: make(map[string]QuickstartCapability),
	}
}

func normalizeID(id string) string {
	return strings.ToLower(strings.TrimSpace(id))
}

// Register adds or replaces an agent driver and indexes any declared aliases.
func (r *Registry) Register(d AgentDriver) {
	if r == nil || d == nil {
		return
	}
	id := normalizeID(d.ID())
	if id == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.drivers[id]; !exists {
		r.order = append(r.order, id)
	}
	r.drivers[id] = d
	if ap, ok := d.(AliasProvider); ok {
		for _, alias := range ap.Aliases() {
			if norm := normalizeID(alias); norm != "" && norm != id {
				r.aliases[norm] = id
			}
		}
	}
	r.version.Add(1)
}

// Version returns a monotonically increasing revision incremented on every driver registration.
func (r *Registry) Version() uint64 {
	if r == nil {
		return 0
	}
	return r.version.Load()
}

// RegisterQuickstartTarget registers quickstart metadata for standalone onboarding targets
// that are not full catalog agents (e.g., droid, qwen_code, jetbrains, universal).
func (r *Registry) RegisterQuickstartTarget(targetID string, spec QuickstartCapability) {
	if r == nil {
		return
	}
	id := normalizeID(targetID)
	if id == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.quickstartTargets[id] = spec
}

// ResolveID maps an agent ID or registered alias to its canonical lowercase driver ID.
func (r *Registry) ResolveID(id string) string {
	norm := normalizeID(id)
	if norm == "" || r == nil {
		return norm
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if canonical, ok := r.aliases[norm]; ok {
		return canonical
	}
	return norm
}

func (r *Registry) getLocked(id string) (AgentDriver, bool) {
	norm := normalizeID(id)
	if norm == "" {
		return nil, false
	}
	if d, ok := r.drivers[norm]; ok {
		return d, true
	}
	if canonical, ok := r.aliases[norm]; ok {
		d, exists := r.drivers[canonical]
		return d, exists
	}
	return nil, false
}

// Get retrieves a driver by canonical ID or registered alias.
func (r *Registry) Get(id string) (AgentDriver, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.getLocked(id)
}

// All returns all registered drivers in deterministic registration order.
func (r *Registry) All() []AgentDriver {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]AgentDriver, 0, len(r.order))
	for _, id := range r.order {
		if d, ok := r.drivers[id]; ok {
			out = append(out, d)
		}
	}
	return out
}

// IDs returns all canonical registered driver IDs sorted ascending.
func (r *Registry) IDs() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.drivers))
	for id := range r.drivers {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// LookupVisualConfig returns the driver's VisualConfigDriver capability if supported.
func (r *Registry) LookupVisualConfig(id string) (VisualConfigDriver, bool) {
	d, ok := r.Get(id)
	if !ok {
		return nil, false
	}
	cap, ok := d.(VisualConfigDriver)
	return cap, ok
}

// LookupAuthPolicy returns the driver's AuthPolicyDriver capability if supported.
func (r *Registry) LookupAuthPolicy(id string) (AuthPolicyDriver, bool) {
	d, ok := r.Get(id)
	if !ok {
		return nil, false
	}
	cap, ok := d.(AuthPolicyDriver)
	if !ok {
		return nil, false
	}
	if cap.DefaultOfficialAuthMode() == "" &&
		cap.DefaultAPIKeyAuthMode() == "" &&
		len(cap.OfficialEndpoints()) == 0 &&
		len(cap.EnvKeyNames()) == 0 &&
		len(cap.AuthHintKeys()) == 0 {
		return nil, false
	}
	return cap, true
}

// LookupVersionSource returns the driver's VersionSourceDriver capability if supported.
func (r *Registry) LookupVersionSource(id string) (VersionSourceDriver, bool) {
	d, ok := r.Get(id)
	if !ok {
		return nil, false
	}
	cap, ok := d.(VersionSourceDriver)
	if !ok {
		return nil, false
	}
	rc := cap.ReleaseChannel()
	if rc.DefaultCLIChannel == "" && len(rc.Sources) == 0 && len(rc.DesktopSources) == 0 && len(rc.UpdateOptions) == 0 {
		return nil, false
	}
	return cap, true
}

// LookupProtocolProfile returns the driver's ProtocolProfileDriver capability if supported.
func (r *Registry) LookupProtocolProfile(id string) (ProtocolProfileDriver, bool) {
	d, ok := r.Get(id)
	if !ok {
		return nil, false
	}
	cap, ok := d.(ProtocolProfileDriver)
	if !ok {
		return nil, false
	}
	if cap.PrimaryProtocol() == "" && len(cap.SupportedProtocols()) == 0 && cap.WireProtocol().Code == "" && !cap.WireProtocol().DetectFromConfig {
		return nil, false
	}
	return cap, true
}

// LookupOAuthAccount returns the driver's OAuthAccountDriver capability if supported.
func (r *Registry) LookupOAuthAccount(id string) (OAuthAccountDriver, bool) {
	d, ok := r.Get(id)
	if !ok {
		return nil, false
	}
	cap, ok := d.(OAuthAccountDriver)
	if !ok {
		return nil, false
	}
	if cap.OAuthProviderLabel() == "" && len(cap.OAuthCredentialFiles()) == 0 && len(cap.ProfileOAuthSlots()) == 0 {
		return nil, false
	}
	return cap, true
}

// LookupQuickstartMeta returns the driver's QuickstartMetaDriver capability if supported.
func (r *Registry) LookupQuickstartMeta(id string) (QuickstartMetaDriver, bool) {
	d, ok := r.Get(id)
	if !ok {
		return nil, false
	}
	cap, ok := d.(QuickstartMetaDriver)
	if !ok {
		return nil, false
	}
	if !cap.QuickstartSpec().Supported {
		return nil, false
	}
	return cap, true
}

// LookupAutoCompactSpec returns the driver's AutoCompactSpec capability if supported.
func (r *Registry) LookupAutoCompactSpec(id string) (AutoCompactSpec, bool) {
	d, ok := r.Get(id)
	if !ok {
		return AutoCompactSpec{}, false
	}
	cap, ok := d.(AutoCompactDriver)
	if !ok {
		return AutoCompactSpec{}, false
	}
	spec := cap.AutoCompactSpec()
	if !spec.Supported || spec.KeyName == "" {
		return AutoCompactSpec{}, false
	}
	return spec, true
}

// LookupQuickstartSpec returns quickstart capability metadata from either a registered agent driver
// or a standalone quickstart target registration.
func (r *Registry) LookupQuickstartSpec(targetID string) (QuickstartCapability, bool) {
	if r == nil {
		return QuickstartCapability{}, false
	}
	if cap, ok := r.LookupQuickstartMeta(targetID); ok {
		return cap.QuickstartSpec(), true
	}
	norm := normalizeID(targetID)
	r.mu.RLock()
	defer r.mu.RUnlock()
	if spec, ok := r.quickstartTargets[norm]; ok && spec.Supported {
		return spec, true
	}
	return QuickstartCapability{}, false
}

// LookupMCPFormat returns the driver's MCPFormatDriver capability if supported.
func (r *Registry) LookupMCPFormat(id string) (MCPFormatDriver, bool) {
	d, ok := r.Get(id)
	if !ok {
		return nil, false
	}
	cap, ok := d.(MCPFormatDriver)
	if !ok {
		return nil, false
	}
	if cap.MCPConfigFormat() == "" || cap.MCPTopKey() == "" {
		return nil, false
	}
	return cap, true
}

// LookupLifecycleSpec returns the driver's LifecycleSpecDriver capability if supported.
func (r *Registry) LookupLifecycleSpec(id string) (LifecycleSpecDriver, bool) {
	d, ok := r.Get(id)
	if !ok {
		return nil, false
	}
	cap, ok := d.(LifecycleSpecDriver)
	if !ok {
		return nil, false
	}
	if cap.UninstallSpec().IsEmpty() {
		return nil, false
	}
	return cap, true
}

// UninstallSpecFor returns a copy of the registered UninstallSpec for an agent ID or alias.
func (r *Registry) UninstallSpecFor(id string) (UninstallSpec, bool) {
	cap, ok := r.LookupLifecycleSpec(id)
	if !ok {
		return UninstallSpec{}, false
	}
	return cap.UninstallSpec(), true
}
