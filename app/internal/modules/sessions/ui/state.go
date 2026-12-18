package ui

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/filelock"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/modules/sessions"
)

// --- SessionReader adapter ---

type sessionReaderAdapter struct {
	m *Module
}

func (r *sessionReaderAdapter) LoadAllSessions() ([]model.SessionMeta, error) {
	if r == nil || r.m == nil {
		return nil, nil
	}
	if r.m.isDemo() || r.m.store == nil {
		return r.m.AllSessions(), nil
	}
	stored, err := r.m.store.LoadAllSessions()
	if err != nil {
		return nil, err
	}
	var remote []sessions.SessionMeta
	for _, meta := range r.m.allSessions {
		if isSSHEnvID(meta.EnvID) {
			remote = append(remote, meta)
		}
	}
	return mergeAndSortSessions(stored, remote), nil
}

func (r *sessionReaderAdapter) Search(q model.SearchQuery) ([]model.SearchResult, error) {
	if r == nil || r.m == nil {
		return nil, nil
	}
	useStore := !r.m.isDemo() && r.m.store != nil
	var out []model.SearchResult
	seen := map[string]bool{}
	if useStore {
		metas, err := r.m.store.Search(q)
		if err != nil {
			return nil, err
		}
		out = make([]model.SearchResult, 0, len(metas))
		for _, meta := range metas {
			out = append(out, model.SearchResult{Meta: meta, MatchKind: "fts"})
			seen[meta.Key] = true
		}
	}
	needle := strings.ToLower(strings.TrimSpace(q.Text))
	for _, s := range r.m.allSessions {
		if q.Limit > 0 && len(out) >= q.Limit {
			break
		}
		if seen[s.Key] || (useStore && !isSSHEnvID(s.EnvID)) {
			continue
		}
		if q.AgentID != "" && !matchesSessionAgentFilter(s.AgentID, q.AgentID) {
			continue
		}
		if q.EnvID != "" && !strings.EqualFold(s.EnvID, q.EnvID) {
			continue
		}
		if q.EnvPrefix != "" && !strings.HasPrefix(strings.ToLower(s.EnvID), strings.ToLower(q.EnvPrefix)) {
			continue
		}
		if q.ProjectDir != "" && !equalPath(s.ProjectDir, q.ProjectDir) {
			continue
		}
		if needle != "" {
			hay := strings.ToLower(s.Title + " " + s.Summary + " " + s.ProjectDir + " " + s.AgentName + " " + s.Model + " " + s.SessionID + " " + s.EnvLabel + " " + s.EnvID)
			if !strings.Contains(hay, needle) {
				continue
			}
		}
		out = append(out, model.SearchResult{Meta: s, MatchKind: "meta"})
		if q.Limit > 0 && len(out) >= q.Limit {
			break
		}
	}
	return out, nil
}

func (r *sessionReaderAdapter) FindSession(key string) (model.SessionMeta, bool) {
	if r == nil || r.m == nil {
		return model.SessionMeta{}, false
	}
	return r.m.FindSession(key)
}

func (r *sessionReaderAdapter) LoadDetail(meta model.SessionMeta) (*model.SessionDetail, error) {
	if r == nil || r.m == nil {
		return nil, nil
	}
	if r.m.isDemo() {
		if d, ok := r.m.demoDetails[meta.Key]; ok {
			cp := d
			return &cp, nil
		}
		return &model.SessionDetail{Meta: meta}, nil
	}
	var (
		det sessions.SessionDetail
		err error
	)
	det, err = r.m.loadSessionDetail(meta, r.m.store, r.m.cfg().Storage.EnableDetailCache)
	if err != nil {
		return nil, err
	}
	return &det, nil
}

// --- Host event subscriptions, remote SSH merge & session scanning ---

func (m *Module) isStopped() bool {
	if m.stopCh == nil {
		return false
	}
	select {
	case <-m.stopCh:
		return true
	default:
		return false
	}
}

func (m *Module) privacyMask() bool {
	return host.PrivacyMaskEnabled(m.host)
}

func (m *Module) maskPath(raw string) string {
	if !m.privacyMask() {
		return raw
	}
	return privacy.MaskPath(raw)
}

func (m *Module) maskEnvLabel(raw string) string {
	if !m.privacyMask() {
		return raw
	}
	return privacy.MaskEnvLabel(raw)
}

func (m *Module) maskFreeText(raw string) string {
	if !m.privacyMask() {
		return raw
	}
	return privacy.MaskFreeText(privacy.MaskPath(raw))
}

func (m *Module) subscribeHostEvents() {
	m.unsubscribeHostEvents()
	if m.host == nil || m.host.Events() == nil {
		return
	}
	bus := m.host.Events()
	unsubs := []func(){
		uistore.Subscribe(bus, func(ev host.RefreshRequestedEvent) {
			if m.isDemo() || m.isStopped() {
				return
			}
			envs := append([]envscan.Environment(nil), ev.Environments...)
			m.updateUI(func() {
				if m.isDemo() || m.isStopped() {
					return
				}
				m.RefreshSessionsAsync(envs)
			})
		}),
		uistore.Subscribe(bus, func(ev host.RemoteHostSyncEvent) {
			if m.isStopped() {
				return
			}
			evCopy := host.RemoteHostSyncEvent{
				Env:      ev.Env,
				Sessions: append([]model.SessionMeta(nil), ev.Sessions...),
			}
			m.updateUI(func() {
				if m.isStopped() {
					return
				}
				m.applyRemoteHostSync(evCopy)
			})
		}),
		uistore.Subscribe(bus, func(_ host.SessionAnnotationsChangedEvent) {
			m.annotRev.Add(1)
			if m.pinnedOnly && !m.isStopped() && m.hasActiveSearchQuery() {
				m.runOnUI(func() {
					if m.pinnedOnly && !m.isStopped() && m.hasActiveSearchQuery() {
						m.applySessionFilterLocked()
					}
				})
			}
		}),
		uistore.Subscribe(bus, func(_ host.ConfigChangedEvent) {
			if m.isStopped() {
				return
			}
			m.setRelTimeNow(time.Now())
			m.relTimeBucket++
			m.filterRev.Bump()
			m.listRev.Bump()
			m.detailRev.Bump()
		}),
		uistore.Subscribe(bus, func(_ host.LocaleChangedEvent) {
			if m.isStopped() {
				return
			}
			m.setRelTimeNow(time.Now())
			m.relTimeBucket++
			m.filterRev.Bump()
			m.listRev.Bump()
			m.detailRev.Bump()
		}),
	}
	m.eventUnsubsMu.Lock()
	m.eventUnsubs = unsubs
	m.eventUnsubsMu.Unlock()
}

func (m *Module) unsubscribeHostEvents() {
	m.eventUnsubsMu.Lock()
	unsubs := m.eventUnsubs
	m.eventUnsubs = nil
	m.eventUnsubsMu.Unlock()
	for _, fn := range unsubs {
		if fn != nil {
			fn()
		}
	}
}

// RefreshSessionsAsync runs an incremental local scan across envs, syncs the SQLite store,
// merges any synced remote SSH sessions, re-applies filters, and publishes SessionsRefreshedEvent.
func (m *Module) RefreshSessionsAsync(envs []envscan.Environment) {
	if m.isDemo() {
		m.LoadDemoData()
		return
	}
	if m.isStopped() {
		return
	}
	if len(envs) == 0 {
		envs = m.environments()
	}
	envList := append([]envscan.Environment(nil), envs...)
	if m.scanning {
		m.pendingRefresh = true
		m.pendingRefreshEnvs = envList
		return
	}
	m.scanning = true
	cached := filterNonSSHSessions(m.allSessions)
	st := m.store
	scan := m.scanFn
	if scan == nil {
		scan = sessions.ScanAllWithCacheReport
	}
	go func() {
		if len(cached) == 0 && st != nil {
			if fromDB, err := st.LoadAllSessions(); err == nil && len(fromDB) > 0 {
				cached = filterNonSSHSessions(fromDB)
			}
		}
		report := scan(envList, cached)
		localSessions := filterNonSSHSessions(report.Sessions)
		if st != nil {
			_, _, _ = st.SyncSessionsIncrementalScoped(localSessions, report.ScannedEnvIDs, report.PreserveEnvIDs)
		}
		var bodyProg sessions.BodyIndexProgress
		if st != nil {
			bodyProg, _ = st.BodyIndexStats()
		}
		m.updateUI(func() {
			if m.isStopped() {
				m.scanning = false
				return
			}
			var snapSessions []sessions.SessionMeta
			if prov, ok := host.UseService[registry.RemoteDiscoveryProvider](m.host); ok && prov != nil {
				snap := prov.RemoteSnapshot()
				m.captureRemoteSnapshotLocked(snap)
				snapSessions = snap.Sessions
			}
			remote := m.collectRemoteSessionsLocked("", snapSessions)
			m.setAllSessionsLocked(mergeAndSortSessions(localSessions, remote))
			m.bodyIndexStats = bodyProg
			m.indexProgRev.Bump()
			m.scanning = false
			m.applySessionFilterLocked()
			m.publishSessionsRefreshed(len(m.allSessions))
			if m.pendingRefresh {
				nextEnvs := m.pendingRefreshEnvs
				m.pendingRefresh = false
				m.pendingRefreshEnvs = nil
				m.RefreshSessionsAsync(nextEnvs)
			}
		})
		if !m.isStopped() {
			m.StartBackgroundBodyIndexing()
		}
	}()
}

func (m *Module) reloadSessionsAsync() {
	m.RefreshSessionsAsync(m.environments())
}

func (m *Module) captureRemoteSnapshotLocked(snap registry.RemoteDiscoverySnapshot) {
	if m.remoteEnvs == nil {
		m.remoteEnvs = make(map[string]envscan.Environment)
	}
	for _, env := range snap.Envs {
		k := strings.ToLower(strings.TrimSpace(env.ID))
		if k != "" {
			m.remoteEnvs[k] = env
		}
	}
}

func (m *Module) applyRemoteHostSync(ev host.RemoteHostSyncEvent) {
	if m.remoteSessionsByEnv == nil {
		m.remoteSessionsByEnv = make(map[string][]sessions.SessionMeta)
	}
	envID := strings.TrimSpace(ev.Env.ID)
	envKey := strings.ToLower(envID)
	incoming := normalizeRemoteSessions(ev.Env, ev.Sessions)

	var snapSessions []sessions.SessionMeta
	if prov, ok := host.UseService[registry.RemoteDiscoveryProvider](m.host); ok && prov != nil {
		snap := prov.RemoteSnapshot()
		m.captureRemoteSnapshotLocked(snap)
		snapSessions = snap.Sessions
	}

	if envKey != "" {
		if len(incoming) > 0 {
			m.remoteSessionsByEnv[envKey] = incoming
		} else if len(snapSessions) > 0 {
			var matched []sessions.SessionMeta
			for _, s := range snapSessions {
				if strings.EqualFold(strings.TrimSpace(s.EnvID), envID) {
					matched = append(matched, normalizeRemoteSessionMeta(ev.Env, s))
				}
			}
			if len(matched) > 0 {
				m.remoteSessionsByEnv[envKey] = matched
			} else {
				delete(m.remoteSessionsByEnv, envKey)
			}
		} else {
			delete(m.remoteSessionsByEnv, envKey)
		}
		if ev.Env.Kind == envscan.KindSSH || strings.HasPrefix(envKey, "ssh:") {
			if m.remoteEnvs == nil {
				m.remoteEnvs = make(map[string]envscan.Environment)
			}
			if len(m.remoteSessionsByEnv[envKey]) > 0 {
				m.remoteEnvs[envKey] = ev.Env
			} else {
				delete(m.remoteEnvs, envKey)
			}
		}
	} else if len(incoming) > 0 {
		grouped := map[string][]sessions.SessionMeta{}
		for _, s := range incoming {
			k := strings.ToLower(strings.TrimSpace(s.EnvID))
			if k == "" {
				k = "ssh:remote"
				s.EnvID = k
			}
			grouped[k] = append(grouped[k], s)
		}
		for k, list := range grouped {
			m.remoteSessionsByEnv[k] = list
		}
	} else if len(snapSessions) > 0 {
		next := map[string][]sessions.SessionMeta{}
		for _, s := range snapSessions {
			k := strings.ToLower(strings.TrimSpace(s.EnvID))
			if k == "" {
				continue
			}
			next[k] = append(next[k], normalizeRemoteSessionMeta(envscan.Environment{
				ID:    s.EnvID,
				Label: s.EnvLabel,
				Kind:  envscan.KindSSH,
			}, s))
		}
		m.remoteSessionsByEnv = next
	}

	base := make([]sessions.SessionMeta, 0, len(m.allSessions))
	for _, s := range m.allSessions {
		sEnvKey := strings.ToLower(strings.TrimSpace(s.EnvID))
		if envKey != "" && sEnvKey == envKey {
			continue
		}
		if envKey == "" && strings.HasPrefix(sEnvKey, "ssh:") {
			continue
		}
		base = append(base, s)
	}

	remote := m.collectRemoteSessionsLocked(envKey, snapSessions)
	m.setAllSessionsLocked(mergeAndSortSessions(base, remote))
	m.applySessionFilterLocked()
	m.publishSessionsRefreshed(len(m.allSessions))
}

func (m *Module) collectRemoteSessionsLocked(overrideEnvKey string, snapSessions []sessions.SessionMeta) []sessions.SessionMeta {
	byEnv := make(map[string][]sessions.SessionMeta, len(m.remoteSessionsByEnv)+2)
	if overrideEnvKey == "" {
		// Full refresh path: start from remembered remote sessions, then let live provider snapshot take precedence per env.
		for k, list := range m.remoteSessionsByEnv {
			byEnv[k] = append([]sessions.SessionMeta(nil), list...)
		}
		if len(snapSessions) > 0 {
			snapByEnv := make(map[string][]sessions.SessionMeta)
			for _, s := range snapSessions {
				k := strings.ToLower(strings.TrimSpace(s.EnvID))
				if k == "" {
					continue
				}
				env := m.remoteEnvs[k]
				if env.ID == "" {
					env = envscan.Environment{ID: s.EnvID, Label: s.EnvLabel, Kind: envscan.KindSSH}
				}
				snapByEnv[k] = append(snapByEnv[k], normalizeRemoteSessionMeta(env, s))
			}
			for k, list := range snapByEnv {
				byEnv[k] = list
			}
		}
	} else {
		// Incremental RemoteHostSyncEvent path: include other envs from provider snapshot if not yet tracked,
		// and always let m.remoteSessionsByEnv govern the synced envKey.
		for _, s := range snapSessions {
			k := strings.ToLower(strings.TrimSpace(s.EnvID))
			if k == "" || k == overrideEnvKey {
				continue
			}
			if _, exists := m.remoteSessionsByEnv[k]; exists {
				continue
			}
			env := m.remoteEnvs[k]
			if env.ID == "" {
				env = envscan.Environment{ID: s.EnvID, Label: s.EnvLabel, Kind: envscan.KindSSH}
			}
			byEnv[k] = append(byEnv[k], normalizeRemoteSessionMeta(env, s))
		}
		for k, list := range m.remoteSessionsByEnv {
			byEnv[k] = append([]sessions.SessionMeta(nil), list...)
		}
	}

	var out []sessions.SessionMeta
	for _, list := range byEnv {
		out = append(out, list...)
	}
	return out
}

func normalizeRemoteSessions(env envscan.Environment, list []model.SessionMeta) []sessions.SessionMeta {
	if len(list) == 0 {
		return nil
	}
	out := make([]sessions.SessionMeta, 0, len(list))
	for _, s := range list {
		out = append(out, normalizeRemoteSessionMeta(env, s))
	}
	return out
}

func normalizeRemoteSessionMeta(env envscan.Environment, s model.SessionMeta) sessions.SessionMeta {
	if strings.TrimSpace(s.EnvID) == "" && strings.TrimSpace(env.ID) != "" {
		s.EnvID = strings.TrimSpace(env.ID)
	}
	if strings.TrimSpace(s.EnvLabel) == "" {
		s.EnvLabel = firstNonEmpty(env.Label, env.SSHHost, s.EnvID)
	}
	if strings.TrimSpace(s.Key) == "" {
		s.Key = fmt.Sprintf("%s:%s:%s", strings.TrimSpace(s.EnvID), strings.TrimSpace(s.AgentID), strings.TrimSpace(s.SessionID))
	}
	return s
}

func isSSHEnvID(envID string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(envID)), "ssh:")
}

func filterNonSSHSessions(list []sessions.SessionMeta) []sessions.SessionMeta {
	if len(list) == 0 {
		return nil
	}
	out := make([]sessions.SessionMeta, 0, len(list))
	for _, s := range list {
		if isSSHEnvID(s.EnvID) {
			continue
		}
		out = append(out, s)
	}
	return out
}

func mergeAndSortSessions(base, overlay []sessions.SessionMeta) []sessions.SessionMeta {
	dedup := make(map[string]sessions.SessionMeta, len(base)+len(overlay))
	put := func(s sessions.SessionMeta, prefer bool) {
		key := strings.TrimSpace(s.Key)
		if key == "" {
			key = fmt.Sprintf("%s:%s:%s", strings.TrimSpace(s.EnvID), strings.TrimSpace(s.AgentID), strings.TrimSpace(s.SessionID))
			s.Key = key
		}
		if prev, exists := dedup[key]; !exists || prefer || s.LastActiveAt > prev.LastActiveAt {
			dedup[key] = s
		}
	}
	for _, s := range base {
		put(s, false)
	}
	for _, s := range overlay {
		put(s, true)
	}
	out := make([]sessions.SessionMeta, 0, len(dedup))
	for _, s := range dedup {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].LastActiveAt != out[j].LastActiveAt {
			return out[i].LastActiveAt > out[j].LastActiveAt
		}
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].Key < out[j].Key
	})
	return out
}

func (m *Module) setAllSessionsLocked(list []sessions.SessionMeta) {
	m.allSessions = list
	byKey := make(map[string]model.SessionMeta, len(list))
	byID := make(map[string]model.SessionMeta, len(list))
	var maxActive int64
	for _, s := range list {
		if s.Key != "" {
			byKey[s.Key] = s
		}
		if s.SessionID != "" {
			if _, exists := byID[s.SessionID]; !exists {
				byID[s.SessionID] = s
			}
		}
		if s.LastActiveAt > maxActive {
			maxActive = s.LastActiveAt
		}
	}
	m.latestActiveMs.Store(maxActive)
	m.setRelTimeNow(time.Now())
	m.sessionByKeyMu.Lock()
	m.sessionByKey = byKey
	m.sessionByID = byID
	m.sessionByKeyMu.Unlock()
	m.sessionsRev.Add(1)
}

func sameSessionSourceVersion(cur, incoming sessions.SessionMeta) bool {
	hasCur := cur.SourcePath != "" || cur.SourceMtime != 0 || cur.SourceSize != 0
	hasInc := incoming.SourcePath != "" || incoming.SourceMtime != 0 || incoming.SourceSize != 0
	if !hasCur && !hasInc {
		return true
	}
	return cur.SourcePath == incoming.SourcePath &&
		cur.SourceMtime == incoming.SourceMtime &&
		cur.SourceSize == incoming.SourceSize
}

func detailMetaHasNewPreview(orig, enriched sessions.SessionMeta) bool {
	if enriched.FirstMessage != "" && enriched.FirstMessage != orig.FirstMessage {
		return true
	}
	if enriched.LastMessage != "" && enriched.LastMessage != orig.LastMessage {
		return true
	}
	if enriched.LastMessageRole != "" && enriched.LastMessageRole != orig.LastMessageRole {
		return true
	}
	if enriched.EndStatus != "" && enriched.EndStatus != orig.EndStatus {
		return true
	}
	if enriched.MessageCount > 0 && enriched.MessageCount != orig.MessageCount {
		return true
	}
	return false
}

func (m *Module) mergeEnrichedSessionMetaLocked(enriched sessions.SessionMeta) {
	if enriched.Key == "" {
		return
	}
	mergeInto := func(dst *sessions.SessionMeta) bool {
		if !sameSessionSourceVersion(*dst, enriched) {
			return false
		}
		changed := false
		if enriched.FirstMessage != "" && dst.FirstMessage != enriched.FirstMessage {
			dst.FirstMessage = enriched.FirstMessage
			changed = true
		}
		if enriched.LastMessage != "" && dst.LastMessage != enriched.LastMessage {
			dst.LastMessage = enriched.LastMessage
			changed = true
		}
		if enriched.LastMessageRole != "" && dst.LastMessageRole != enriched.LastMessageRole {
			dst.LastMessageRole = enriched.LastMessageRole
			changed = true
		}
		if enriched.EndStatus != "" && dst.EndStatus != enriched.EndStatus {
			dst.EndStatus = enriched.EndStatus
			changed = true
		}
		if enriched.MessageCount > 0 && dst.MessageCount != enriched.MessageCount {
			dst.MessageCount = enriched.MessageCount
			changed = true
		}
		if enriched.TotalInputTokens > 0 && dst.TotalInputTokens != enriched.TotalInputTokens {
			dst.TotalInputTokens = enriched.TotalInputTokens
			changed = true
		}
		if enriched.TotalOutputTokens > 0 && dst.TotalOutputTokens != enriched.TotalOutputTokens {
			dst.TotalOutputTokens = enriched.TotalOutputTokens
			changed = true
		}
		if enriched.Model != "" && dst.Model != enriched.Model {
			dst.Model = enriched.Model
			changed = true
		}
		return changed
	}
	anyChanged := false
	for i := range m.allSessions {
		if m.allSessions[i].Key == enriched.Key {
			updated := m.allSessions[i]
			if mergeInto(&updated) {
				// Copy-on-write so background search goroutines holding an earlier slice snapshot
				// never race with UI-thread preview backfills.
				nextAll := append([]sessions.SessionMeta(nil), m.allSessions...)
				nextAll[i] = updated
				m.allSessions = nextAll
				anyChanged = true
				m.sessionByKeyMu.Lock()
				if m.sessionByKey != nil {
					m.sessionByKey[enriched.Key] = updated
				}
				if updated.SessionID != "" && m.sessionByID != nil {
					m.sessionByID[updated.SessionID] = updated
				}
				m.sessionByKeyMu.Unlock()
			}
			break
		}
	}
	for i := range m.sessions {
		if m.sessions[i].Key == enriched.Key {
			updated := m.sessions[i]
			if mergeInto(&updated) {
				nextSess := append([]sessions.SessionMeta(nil), m.sessions...)
				nextSess[i] = updated
				m.sessions = nextSess
				anyChanged = true
			}
			break
		}
	}
	if anyChanged {
		m.sessionsRev.Add(1)
	}
}

// SetSessions replaces the in-memory session list, re-applies filters, and notifies subscribers.
func (m *Module) SetSessions(list []sessions.SessionMeta) {
	m.setAllSessionsLocked(append([]sessions.SessionMeta(nil), list...))
	m.applySessionFilterLocked()
	m.publishSessionsRefreshed(len(m.allSessions))
}

// SetFilters updates environment, agent, and project filters and re-applies filtering.
func (m *Module) SetFilters(envFilter, agentFilter, projectFilter string) {
	if envFilter != "" {
		m.sessionEnvFilter = envFilter
	}
	if agentFilter != "" {
		m.sessionAgentFilter = agentFilter
	}
	m.projectFilter = strings.TrimSpace(projectFilter)
	m.applySessionFilterLocked()
}

// FilteredSessions returns the currently displayed sessions after env, agent, query, project, and pin filters.
func (m *Module) FilteredSessions() []sessions.SessionMeta {
	return m.filteredDisplaySessions(m.projectFilter)
}

func containsLowerFold(s, lowerNeedle string) bool {
	if s == "" {
		return false
	}
	return strings.Contains(strings.ToLower(s), lowerNeedle)
}

func sessionMetaMatchesQuery(s sessions.SessionMeta, lowerQ string) bool {
	if lowerQ == "" {
		return true
	}
	return containsLowerFold(s.Title, lowerQ) ||
		containsLowerFold(s.Summary, lowerQ) ||
		containsLowerFold(s.FirstMessage, lowerQ) ||
		containsLowerFold(s.LastMessage, lowerQ) ||
		containsLowerFold(s.ProjectDir, lowerQ) ||
		containsLowerFold(s.AgentName, lowerQ) ||
		containsLowerFold(s.Model, lowerQ) ||
		containsLowerFold(s.SessionID, lowerQ) ||
		containsLowerFold(s.EnvLabel, lowerQ) ||
		containsLowerFold(s.EnvID, lowerQ)
}

func (m *Module) applySessionFilterLocked() {
	m.applySessionFilterCoreLocked(true)
}

func (m *Module) applySessionFilterCoreLocked(bump bool) {
	rawQ := ""
	q := ""
	if m.host != nil && m.host.ActiveModule() == host.ModuleSessions {
		rawQ = strings.TrimSpace(m.host.Query())
		q = strings.ToLower(rawQ)
	}
	if !m.isDemo() && m.store != nil && q != "" {
		m.scheduleAsyncSearchLocked(rawQ, q)
		return
	}

	m.searchRunner.Cancel()
	out := make([]sessions.SessionMeta, 0, len(m.allSessions))
	for _, s := range m.allSessions {
		if !matchesSessionAgentFilter(s.AgentID, m.sessionAgentFilter) {
			continue
		}
		if !matchesEnvFilter(s.EnvID, m.sessionEnvFilter) {
			continue
		}
		if q != "" && !sessionMetaMatchesQuery(s, q) {
			continue
		}
		out = append(out, s)
	}
	m.sessions = out
	m.searchResultsRev++
	m.reconcileSelectedSessionCoreLocked(bump)
	if bump {
		m.filterRev.Bump()
		m.listRev.Bump()
	}
}

func sessionMetaSourceChanged(loaded, latest sessions.SessionMeta) bool {
	if loaded.Key != latest.Key {
		return true
	}
	hasLoadedSrc := loaded.SourcePath != "" || loaded.SourceMtime != 0 || loaded.SourceSize != 0
	hasLatestSrc := latest.SourcePath != "" || latest.SourceMtime != 0 || latest.SourceSize != 0
	if hasLoadedSrc || hasLatestSrc {
		if loaded.SourcePath != latest.SourcePath ||
			loaded.SourceMtime != latest.SourceMtime ||
			loaded.SourceSize != latest.SourceSize {
			return true
		}
		if strings.HasPrefix(loaded.SourcePath, "sqlite:") || strings.HasPrefix(loaded.SourcePath, "cursor-vscdb:") {
			if latest.LastActiveAt != 0 && loaded.LastActiveAt != 0 && latest.LastActiveAt != loaded.LastActiveAt {
				return true
			}
		}
		return false
	}
	return loaded.LastActiveAt != latest.LastActiveAt ||
		loaded.MessageCount != latest.MessageCount ||
		loaded.Title != latest.Title ||
		loaded.Summary != latest.Summary
}

func sessionMetaMatchesSource(a, b sessions.SessionMeta) bool {
	return !sessionMetaSourceChanged(a, b)
}

func normalizeLoadedDetailMeta(detail *sessions.SessionDetail, requested sessions.SessionMeta) {
	if detail == nil {
		return
	}
	if detail.Meta.Key == "" {
		detail.Meta.Key = requested.Key
	}
	if detail.Meta.SourcePath == "" {
		detail.Meta.SourcePath = requested.SourcePath
	}
	if detail.Meta.SourceSize == 0 && requested.SourceSize != 0 {
		detail.Meta.SourceSize = requested.SourceSize
	}
	if detail.Meta.SourceMtime == 0 && requested.SourceMtime != 0 {
		detail.Meta.SourceMtime = requested.SourceMtime
	}
	if detail.Meta.LastActiveAt == 0 && requested.LastActiveAt != 0 {
		detail.Meta.LastActiveAt = requested.LastActiveAt
	}
}

func mergedLoadedSessionMeta(requested, loaded sessions.SessionMeta) sessions.SessionMeta {
	out := requested
	if out.Key == "" {
		out.Key = loaded.Key
	}
	if loaded.SourcePath != "" {
		out.SourcePath = loaded.SourcePath
	}
	if loaded.SourceSize != 0 {
		out.SourceSize = loaded.SourceSize
	}
	if loaded.SourceMtime != 0 {
		out.SourceMtime = loaded.SourceMtime
	}
	if out.LastActiveAt == 0 && loaded.LastActiveAt != 0 {
		out.LastActiveAt = loaded.LastActiveAt
	}
	if loaded.MessageCount > out.MessageCount {
		out.MessageCount = loaded.MessageCount
	}
	return out
}

func isLocalFileSessionSource(src string) bool {
	s := strings.TrimSpace(src)
	if s == "" {
		return false
	}
	return !strings.HasPrefix(s, "sqlite:") &&
		!strings.HasPrefix(s, "cursor-vscdb:") &&
		!strings.HasPrefix(s, "ssh://") &&
		!strings.HasPrefix(s, "sftp://")
}

func (m *Module) hasActiveSearchQuery() bool {
	if m.host == nil || m.host.ActiveModule() != host.ModuleSessions {
		return false
	}
	return strings.TrimSpace(m.host.Query()) != ""
}

func (m *Module) currentDetailSourceMeta() (sessions.SessionMeta, bool) {
	if m.sessionDetail == nil {
		return sessions.SessionMeta{}, false
	}
	if m.detailLoadedValid && m.detailLoadedMeta.Key == m.sessionDetail.Meta.Key &&
		sameSessionSourceVersion(m.detailLoadedMeta, m.sessionDetail.Meta) {
		return m.detailLoadedMeta, true
	}
	return m.sessionDetail.Meta, true
}

// IsDetailRefreshing reports whether a non-destructive background reload is in flight for the active session.
func (m *Module) IsDetailRefreshing() bool {
	return m.detailRefreshing
}

func (m *Module) loadDetail(meta sessions.SessionMeta, store *sessions.Store, cache bool) (sessions.SessionDetail, error) {
	if m.loadDetailFn != nil {
		return m.loadDetailFn(meta, store, cache)
	}
	return m.loadSessionDetail(meta, store, cache)
}

func (m *Module) pinnedKeysSnapshot() ([]string, map[string]bool) {
	snap := m.annotStore().Snapshot()
	if len(snap) == 0 {
		return nil, nil
	}
	keys := make([]string, 0, len(snap))
	set := make(map[string]bool, len(snap))
	for k, ann := range snap {
		if ann.Pinned {
			keys = append(keys, k)
			set[k] = true
		}
	}
	return keys, set
}

func (m *Module) scheduleAsyncSearchLocked(rawQ, lowerQ string) {
	st := m.store
	if st == nil {
		return
	}
	agentFilter := m.sessionAgentFilter
	envFilter := m.sessionEnvFilter
	projectFilter := strings.TrimSpace(m.projectFilter)
	pinnedOnly := m.pinnedOnly
	var (
		pinnedKeys []string
		pinnedSet  map[string]bool
	)
	if pinnedOnly {
		pinnedKeys, pinnedSet = m.pinnedKeysSnapshot()
	}

	sq := sessions.SearchQuery{
		Text:       rawQ,
		AgentID:    filterValue(agentFilter),
		ProjectDir: projectFilter,
		Limit:      200,
	}
	switch envFilter {
	case "", "all":
	case "wsl":
		sq.EnvPrefix = "wsl:"
	case "ssh":
		sq.EnvPrefix = "ssh:"
	default:
		sq.EnvID = envFilter
	}
	searchOpts := sessions.SearchOptions{
		SearchQuery:     sq,
		AllowedKeys:     pinnedKeys,
		RestrictToKeys:  pinnedOnly,
		ExactProjectDir: projectFilter != "",
	}
	allSnap := m.allSessions
	debounce := m.searchDebounce
	if debounce <= 0 {
		debounce = 90 * time.Millisecond
	}
	matchesExtra := func(s sessions.SessionMeta) bool {
		if projectFilter != "" && !equalPath(s.ProjectDir, projectFilter) {
			return false
		}
		if pinnedOnly && !pinnedSet[s.Key] {
			return false
		}
		return true
	}
	uistore.RunLatest(&m.searchRunner, context.Background(), m.runOnUI, func(ctx context.Context) []sessions.SessionMeta {
		timer := time.NewTimer(debounce)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-m.stopCh:
			timer.Stop()
			return nil
		case <-timer.C:
		}
		if ctx.Err() != nil || m.isStopped() {
			return nil
		}
		res, err := st.SearchWithOptions(searchOpts)
		if err == nil && len(res) > 0 {
			seen := make(map[string]bool, len(res))
			for _, s := range res {
				seen[s.Key] = true
			}
			for _, s := range allSnap {
				if seen[s.Key] {
					continue
				}
				if !matchesSessionAgentFilter(s.AgentID, agentFilter) || !matchesEnvFilter(s.EnvID, envFilter) || !matchesExtra(s) {
					continue
				}
				if sessionMetaMatchesQuery(s, lowerQ) {
					res = append(res, s)
					seen[s.Key] = true
					if sq.Limit > 0 && len(res) >= sq.Limit {
						break
					}
				}
			}
			return res
		}
		out := make([]sessions.SessionMeta, 0, 32)
		for _, s := range allSnap {
			if !matchesSessionAgentFilter(s.AgentID, agentFilter) || !matchesEnvFilter(s.EnvID, envFilter) || !matchesExtra(s) {
				continue
			}
			if sessionMetaMatchesQuery(s, lowerQ) {
				out = append(out, s)
			}
		}
		return out
	}, func(res []sessions.SessionMeta) {
		if m.isStopped() {
			return
		}
		m.sessions = res
		m.searchResultsRev++
		m.reconcileSelectedSessionLocked()
		m.filterRev.Bump()
		m.listRev.Bump()
	})
}

func (m *Module) reconcileSelectedSessionLocked() {
	m.reconcileSelectedSessionCoreLocked(true)
}

func (m *Module) reconcileSelectedSessionCoreLocked(bump bool) {
	if len(m.sessions) == 0 {
		m.detailRunner.Cancel()
		m.selectedSessionKey = ""
		m.sessionDetail = nil
		m.sessionLoading = false
		m.detailLoadedValid = false
		m.detailLoadingActive = false
		m.detailRefreshing = false
		if bump {
			m.detailRev.Bump()
		}
		return
	}
	for _, s := range m.sessions {
		if s.Key == m.selectedSessionKey {
			if m.isDemo() {
				if m.sessionDetail == nil {
					m.loadSessionDetailAsync(s, false, bump)
					return
				}
				if curMeta, ok := m.currentDetailSourceMeta(); !ok || sessionMetaSourceChanged(curMeta, s) {
					m.loadSessionDetailAsync(s, true, bump)
				}
				return
			}
			if m.detailLoadingActive && m.detailLoadingMeta.Key == s.Key && !sessionMetaSourceChanged(m.detailLoadingMeta, s) {
				return
			}
			if m.sessionDetail == nil {
				m.loadSessionDetailAsync(s, false, bump)
				return
			}
			if curMeta, ok := m.currentDetailSourceMeta(); !ok || sessionMetaSourceChanged(curMeta, s) {
				m.loadSessionDetailAsync(s, true, bump)
			}
			return
		}
	}
	if display := m.computeDisplaySessions(strings.TrimSpace(m.projectFilter)); len(display) > 0 {
		m.loadSessionDetailAsync(display[0], false, bump)
		return
	}
	m.loadSessionDetailAsync(m.sessions[0], false, bump)
}

// SelectSession selects a session and loads its structured messages asynchronously (or immediately in demo mode).
func (m *Module) SelectSession(meta sessions.SessionMeta) {
	m.selectSessionCore(meta, true)
}

func (m *Module) selectSessionCore(meta sessions.SessionMeta, bump bool) {
	preserve := m.selectedSessionKey == meta.Key && m.sessionDetail != nil && m.sessionDetail.Meta.Key == meta.Key
	m.loadSessionDetailAsync(meta, preserve, bump)
}

func (m *Module) loadSessionDetailAsync(meta sessions.SessionMeta, preserveDetail bool, bump bool) {
	if m.selectedSessionKey != meta.Key {
		m.activeTurnIdx = 0
		preserveDetail = false
	}
	m.selectedSessionKey = meta.Key
	if m.isDemo() {
		m.detailRunner.Cancel()
		if preserveDetail && m.msgList != nil && m.msgList.Valid() {
			m.msgList.HoldPlace()
		}
		if d, ok := m.demoDetails[meta.Key]; ok {
			copied := d
			if sessionMetaSourceChanged(copied.Meta, meta) {
				copied.Meta = meta
			}
			m.sessionDetail = &copied
		} else {
			m.sessionDetail = &sessions.SessionDetail{Meta: meta}
		}
		m.detailLoadedMeta = meta
		m.detailLoadedValid = true
		m.detailLoadingActive = false
		m.detailRefreshing = false
		m.sessionLoading = false
		if bump {
			m.listRev.Bump()
			m.detailRev.Bump()
		}
		return
	}
	keepExisting := preserveDetail && m.sessionDetail != nil && m.sessionDetail.Meta.Key == meta.Key
	m.detailLoadingMeta = meta
	m.detailLoadingActive = true
	if keepExisting {
		m.detailRefreshing = true
		m.sessionLoading = false
	} else {
		m.detailRefreshing = false
		m.sessionLoading = true
		m.sessionDetail = nil
		m.detailLoadedValid = false
		if bump {
			m.listRev.Bump()
			m.detailRev.Bump()
		}
	}
	st := m.store
	enableCache := m.cfg().Storage.EnableDetailCache
	displayAtStart := m.sessionDetail
	type detailLoadOutcome struct {
		detail         sessions.SessionDetail
		shouldBackfill bool
		err            error
	}
	uistore.RunLatest(&m.detailRunner, context.Background(), m.runOnUI, func(_ context.Context) detailLoadOutcome {
		detail, err := m.loadDetail(meta, st, enableCache)
		shouldBackfill := err == nil && detailMetaHasNewPreview(meta, detail.Meta)
		if shouldBackfill && !m.isDemo() && !isSSHEnvID(meta.EnvID) && st != nil {
			_ = st.UpdateSessionPreviewMeta(detail.Meta)
		}
		return detailLoadOutcome{
			detail:         detail,
			shouldBackfill: shouldBackfill,
			err:            err,
		}
	}, func(res detailLoadOutcome) {
		m.sessionLoading = false
		m.detailRefreshing = false
		m.detailLoadingActive = false
		if m.isStopped() || m.selectedSessionKey != meta.Key {
			return
		}
		if res.err != nil {
			if !keepExisting {
				m.detailRev.Bump()
			}
			m.toast(i18n.T("t_common_session_load_failed"), i18n.FormatError(res.err), "error")
			return
		}
		detail := res.detail
		normalizeLoadedDetailMeta(&detail, meta)
		loadedMeta := mergedLoadedSessionMeta(meta, detail.Meta)

		// Size and mtime identify a source, but neither orders rewrites or restores.
		curDetailMeta, hasCurDetail := m.currentDetailSourceMeta()
		curMatchesKey := hasCurDetail && curDetailMeta.Key == meta.Key
		if curMatchesKey && m.sessionDetail != displayAtStart {
			return
		}
		if cur, ok := m.FindSession(meta.Key); ok && sessionMetaSourceChanged(meta, cur) && sessionMetaSourceChanged(loadedMeta, cur) {
			if !curMatchesKey || sessionMetaSourceChanged(curDetailMeta, cur) {
				m.loadSessionDetailAsync(cur, curMatchesKey, false)
			}
			return
		}
		if res.shouldBackfill {
			m.mergeEnrichedSessionMetaLocked(detail.Meta)
			m.listRev.Bump()
		}
		if keepExisting && m.msgList != nil && m.msgList.Valid() {
			m.msgList.HoldPlace()
		}
		m.detailLoadedMeta = loadedMeta
		m.detailLoadedValid = true
		m.setRelTimeNow(time.Now())
		m.sessionDetail = &detail
		m.detailRev.Bump()
	})
}

// --- Background & Full Body Indexing ---

// BodyIndexStats returns the latest body-indexing progress snapshot.
func (m *Module) BodyIndexStats() sessions.BodyIndexProgress {
	return m.bodyIndexStats
}

// IsBodyIndexingRunning reports whether a body-indexing pass is currently active.
func (m *Module) IsBodyIndexingRunning() bool {
	return m.bodyIndexRunning.Load()
}

// IsBodyIndexingPaused reports whether the user manually paused body indexing.
func (m *Module) IsBodyIndexingPaused() bool {
	return m.bodyIndexPaused
}

// StartBackgroundBodyIndexing schedules throttled recent-session body indexing in production mode.
func (m *Module) StartBackgroundBodyIndexing() {
	if m.isDemo() || m.isDev() || m.store == nil {
		return
	}
	if !m.bodyIndexRunning.CompareAndSwap(false, true) {
		m.bodyIndexRescan.Store(true)
		return
	}
	initDelay := m.bodyIndexInitDelay
	if initDelay <= 0 {
		initDelay = 12 * time.Second
	}
	itemDelay := m.bodyIndexItemDelay
	if itemDelay <= 0 {
		itemDelay = 150 * time.Millisecond
	}
	batchPause := m.bodyIndexBatchPause
	if batchPause <= 0 {
		batchPause = 2500 * time.Millisecond
	}
	ctx := m.resetBodyIndexCtx()
	m.runOnUI(func() {
		m.bodyIndexScope = "recent"
		m.bodyIndexPaused = false
		m.indexProgRev.Bump()
		uikit.BumpChrome()
	})
	go func() {
		defer func() {
			m.bodyIndexRunning.Store(false)
			m.runOnUI(func() {
				if m.bodyIndexScope == "recent" {
					m.bodyIndexScope = ""
				}
				m.indexProgRev.Bump()
				uikit.BumpChrome()
			})
		}()
		select {
		case <-m.stopCh:
			return
		case <-ctx.Done():
			return
		case <-time.After(initDelay):
		}
		for {
			m.bodyIndexRescan.Store(false)
			sinceMs := time.Now().Add(-time.Duration(sessions.DefaultAutoBodyIndexDays) * 24 * time.Hour).UnixMilli()
			m.runBodyIndexPassWithOptions(ctx, itemDelay, batchPause, sinceMs, sessions.DefaultAutoBodyIndexLimit)
			if st := m.store; st != nil {
				if prog, perr := st.BodyIndexStats(); perr == nil {
					m.runOnUI(func() {
						m.bodyIndexStats = prog
						m.indexProgRev.Bump()
					})
				}
			}
			if ctx.Err() != nil || !m.bodyIndexRescan.Swap(false) {
				return
			}
		}
	}()
}

// StartFullBodyIndexingAsync starts manual full-history session body indexing with pause support.
func (m *Module) StartFullBodyIndexingAsync() {
	if m.isDemo() {
		m.toast(i18n.T("t_demo_mode_title"), i18n.T("t_sessions_body_index_demo_notice"), "info")
		return
	}
	if m.store == nil {
		return
	}
	if m.bodyIndexRunning.Load() {
		if m.bodyIndexScope == "full" {
			return
		}
		m.cancelBodyIndexCtx()
		for i := 0; i < 40 && m.bodyIndexRunning.Load(); i++ {
			time.Sleep(25 * time.Millisecond)
		}
	}
	if !m.bodyIndexRunning.CompareAndSwap(false, true) {
		return
	}
	// Manual full backfill runs unthrottled (respecting explicit test overrides if set).
	itemDelay := m.bodyIndexItemDelay
	batchPause := m.bodyIndexBatchPause
	ctx := m.resetBodyIndexCtx()
	m.runOnUI(func() {
		m.bodyIndexScope = "full"
		m.bodyIndexPaused = false
		m.indexProgRev.Bump()
		uikit.BumpChrome()
	})
	m.toast(i18n.T("t_sessions_body_index_started_title"), i18n.T("t_sessions_body_index_started_desc"), "info")
	go func() {
		defer func() {
			m.bodyIndexRunning.Store(false)
			m.runOnUI(func() {
				m.bodyIndexScope = ""
				m.indexProgRev.Bump()
				uikit.BumpChrome()
			})
		}()
		indexed, failed := m.runBodyIndexPassWithOptions(ctx, itemDelay, batchPause, 0, 0)
		var finalProg sessions.BodyIndexProgress
		if m.store != nil {
			finalProg, _ = m.store.BodyIndexStats()
		}
		canceled := ctx.Err() != nil
		m.runOnUI(func() {
			m.bodyIndexStats = finalProg
			if canceled {
				m.bodyIndexPaused = true
				m.toast(
					i18n.T("t_sessions_body_index_paused_title"),
					i18n.Tf("t_sessions_body_index_progress_desc", i18n.Args{"indexed": finalProg.Indexed, "total": finalProg.Total}),
					"info",
				)
			} else if indexed > 0 || finalProg.Pending == 0 {
				m.bodyIndexPaused = false
				m.toast(
					i18n.T("t_sessions_body_index_done_title"),
					i18n.Tf("t_sessions_body_index_done_desc", i18n.Args{"indexed": finalProg.Indexed, "total": finalProg.Total, "failed": failed}),
					"success",
				)
			}
			m.indexProgRev.Bump()
		})
	}()
}

// PauseBodyIndexing immediately cancels the active body-indexing pass and flushes parsed items.
func (m *Module) PauseBodyIndexing() {
	if !m.bodyIndexRunning.Load() {
		return
	}
	m.cancelBodyIndexCtx()
	m.bodyIndexPaused = true
	m.indexProgRev.Bump()
}

func (m *Module) resetBodyIndexCtx() context.Context {
	m.bodyIndexCancelMu.Lock()
	defer m.bodyIndexCancelMu.Unlock()
	if m.bodyIndexCancel != nil {
		m.bodyIndexCancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.bodyIndexCancel = cancel
	return ctx
}

func (m *Module) cancelBodyIndexCtx() {
	m.bodyIndexCancelMu.Lock()
	cancel := m.bodyIndexCancel
	m.bodyIndexCancel = nil
	m.bodyIndexCancelMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (m *Module) runBodyIndexPassWithOptions(ctx context.Context, itemDelay, batchPause time.Duration, sinceUnixMs int64, maxItems int) (indexed int, failed int) {
	if ctx == nil {
		ctx = context.Background()
	}
	const maxReadyBytes = 4 * 1024 * 1024
	requireComplete := sinceUnixMs <= 0
	maxReadyItems := 32
	defaultBatchSize := 10
	if requireComplete {
		maxReadyItems = 64
		defaultBatchSize = 64
	}
	extractBody := sessions.ExtractSessionBodyForIndex
	if requireComplete {
		extractBody = sessions.ExtractCompleteSessionBodyForIndex
	}
	failedKeys := make(map[string]bool)
	attempted, lastPauseIndexed := 0, 0
	calibrateBatches := m.bodyIndexCalibrateBatches
	if calibrateBatches <= 0 {
		calibrateBatches = 16
	}
	calibrateInterval := m.bodyIndexCalibrateInterval
	if calibrateInterval <= 0 {
		calibrateInterval = 2 * time.Second
	}
	var (
		prog                  sessions.BodyIndexProgress
		hasBaseline           bool
		batchesSinceCalibrate int
		lastCalibrateAt       time.Time
	)
	pushProgress := func(p sessions.BodyIndexProgress) {
		m.runOnUI(func() {
			m.bodyIndexStats = p
			m.indexProgRev.Bump()
		})
	}
	if st := m.store; st != nil {
		if base, perr := st.BodyIndexStats(); perr == nil {
			prog = base
			hasBaseline = true
			lastCalibrateAt = time.Now()
			pushProgress(prog)
		}
	}
	applyProgressDelta := func(st *sessions.Store, delta sessions.BodyIndexBatchDelta) {
		batchesSinceCalibrate++
		if !hasBaseline || batchesSinceCalibrate >= calibrateBatches || time.Since(lastCalibrateAt) >= calibrateInterval {
			if calibrated, perr := st.BodyIndexStats(); perr == nil {
				prog = calibrated
				hasBaseline = true
				batchesSinceCalibrate = 0
				lastCalibrateAt = time.Now()
				pushProgress(prog)
				return
			}
		}
		if delta.CompleteDelta != 0 || delta.SampledDelta != 0 {
			prog.Indexed += delta.CompleteDelta
			prog.Sampled += delta.SampledDelta
			if prog.Sampled < 0 {
				prog.Sampled = 0
			}
			if prog.Indexed < 0 {
				prog.Indexed = 0
			}
			if prog.Total > 0 && prog.Indexed > prog.Total {
				prog.Indexed = prog.Total
			}
			prog.Pending = prog.Total - prog.Indexed
			if prog.Pending < 0 {
				prog.Pending = 0
			}
		}
		pushProgress(prog)
	}
	for {
		select {
		case <-m.stopCh:
			return indexed, failed
		case <-ctx.Done():
			return indexed, failed
		default:
		}
		if maxItems > 0 && attempted >= maxItems {
			return indexed, failed
		}
		st := m.store
		if st == nil {
			return indexed, failed
		}
		batchSize := defaultBatchSize
		if maxItems > 0 && maxItems-attempted < batchSize {
			batchSize = maxItems - attempted
		}
		batch, err := st.SessionsNeedingBodyIndexForMode(batchSize, sinceUnixMs, failedKeys, requireComplete)
		if err != nil || len(batch) == 0 {
			return indexed, failed
		}
		ready := make([]sessions.BodyIndexItem, 0, len(batch))
		readyBytes := 0
		flushReady := func() {
			if len(ready) == 0 {
				return
			}
			committed, delta, berr := st.IndexSessionBodiesBatchWithDelta(ready)
			indexed += committed
			if berr != nil || committed < len(ready) {
				failed += len(ready) - committed
				for _, item := range ready {
					failedKeys[item.Meta.Key] = true
				}
			}
			ready = nil
			readyBytes = 0
			applyProgressDelta(st, delta)
		}
		if requireComplete && len(batch) > 1 {
			workers := 6
			if len(batch) < workers {
				workers = len(batch)
			}
			type extractOutcome struct {
				meta      sessions.SessionMeta
				outMeta   sessions.SessionMeta
				plainText string
				sampled   bool
				err       error
			}
			jobs := make(chan sessions.SessionMeta)
			resCh := make(chan extractOutcome, workers*2)
			var wg sync.WaitGroup
			for w := 0; w < workers; w++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for meta := range jobs {
						select {
						case <-m.stopCh:
							return
						case <-ctx.Done():
							return
						default:
						}
						outMeta, plainText, sampled, derr := extractBody(meta)
						out := extractOutcome{
							meta:      meta,
							outMeta:   outMeta,
							plainText: plainText,
							sampled:   sampled,
							err:       derr,
						}
						select {
						case resCh <- out:
						case <-m.stopCh:
							return
						case <-ctx.Done():
							return
						}
					}
				}()
			}
			var feedWG sync.WaitGroup
			feedWG.Add(1)
			go func() {
				defer feedWG.Done()
				defer close(jobs)
				for _, meta := range batch {
					select {
					case <-m.stopCh:
						return
					case <-ctx.Done():
						return
					case jobs <- meta:
					}
				}
			}()
			go func() {
				wg.Wait()
				close(resCh)
			}()

			canceled := false
			for outcome := range resCh {
				attempted++
				if outcome.err != nil {
					failedKeys[outcome.meta.Key] = true
					failed++
				} else {
					if readyBytes+len(outcome.plainText) > maxReadyBytes || len(ready) >= maxReadyItems {
						flushReady()
					}
					ready = append(ready, sessions.BodyIndexItem{
						Meta:      outcome.outMeta,
						PlainText: outcome.plainText,
						Sampled:   outcome.sampled,
					})
					readyBytes += len(outcome.plainText)
					if readyBytes >= maxReadyBytes || len(ready) >= maxReadyItems {
						flushReady()
					}
				}
				select {
				case <-m.stopCh:
					canceled = true
				case <-ctx.Done():
					canceled = true
				default:
				}
				if canceled {
					break
				}
			}
			feedWG.Wait()
			wg.Wait()
			flushReady()
			if canceled {
				return indexed, failed
			}
			continue
		}
		for _, meta := range batch {
			select {
			case <-m.stopCh:
				flushReady()
				return indexed, failed
			case <-ctx.Done():
				flushReady()
				return indexed, failed
			default:
			}
			if meta.SourceSize >= maxReadyBytes {
				flushReady()
			}
			attempted++
			outMeta, plainText, sampled, derr := extractBody(meta)
			if derr != nil {
				failedKeys[meta.Key] = true
				failed++
			} else {
				if readyBytes+len(plainText) > maxReadyBytes || len(ready) >= maxReadyItems {
					flushReady()
				}
				ready = append(ready, sessions.BodyIndexItem{
					Meta:      outMeta,
					PlainText: plainText,
					Sampled:   sampled,
				})
				readyBytes += len(plainText)
				if readyBytes >= maxReadyBytes || len(ready) >= maxReadyItems {
					flushReady()
				}
			}
			if itemDelay > 0 {
				select {
				case <-m.stopCh:
					flushReady()
					return indexed, failed
				case <-ctx.Done():
					flushReady()
					return indexed, failed
				case <-time.After(itemDelay):
				}
			}
		}
		flushReady()
		if indexed-lastPauseIndexed >= 100 && batchPause > 0 {
			lastPauseIndexed = indexed
			select {
			case <-m.stopCh:
				return indexed, failed
			case <-ctx.Done():
				return indexed, failed
			case <-time.After(batchPause):
			}
		}
	}
}

// --- Local Annotations (Shared Host Store: Pin / Note / Tags) & Batch Cleanup ---

func (m *Module) annotStore() *host.SessionAnnotationStore {
	if m.host != nil {
		return host.SharedAnnotationStore(m.host)
	}
	if m.annotFallback == nil {
		m.annotFallback = host.NewSessionAnnotationStore(nil)
	}
	return m.annotFallback
}

// EnsureSessionAnnotationsLoaded lazily loads shared session_annotations.json from disk.
func (m *Module) EnsureSessionAnnotationsLoaded() {
	m.annotStore().EnsureLoaded()
}

func (m *Module) ensureSessionAnnotationsLoaded() {
	m.EnsureSessionAnnotationsLoaded()
}

// FlushAnnotations synchronously flushes any pending shared session annotation writes to disk.
func (m *Module) FlushAnnotations() error {
	return m.annotStore().Flush()
}

func (m *Module) sessionAnnotationFor(key string) SessionAnnotation {
	return m.annotStore().Get(key)
}

func (m *Module) isSessionPinned(key string) bool {
	return m.annotStore().IsPinned(key)
}

func (m *Module) pinnedSessionCount() int {
	return m.annotStore().PinnedCount()
}

// TogglePinSession pins or unpins a session by key and persists via the shared annotation store.
func (m *Module) TogglePinSession(key string) {
	if strings.TrimSpace(key) == "" {
		return
	}
	pinned := m.annotStore().TogglePin(key)
	m.annotRev.Add(1)
	if m.pinnedOnly && m.hasActiveSearchQuery() {
		m.applySessionFilterLocked()
	} else {
		m.listRev.Bump()
	}
	m.detailRev.Bump()
	if pinned {
		m.toast(i18n.T("t_sessions_toast_pinned"), "", "success")
	} else {
		m.toast(i18n.T("t_sessions_toast_unpinned"), "", "info")
	}
}

func (m *Module) openSessionNoteEditor(key string) {
	if m.noteEditingKey == key {
		m.noteEditingKey = ""
		m.detailRev.Bump()
		return
	}
	ann := m.sessionAnnotationFor(key)
	m.noteEditingKey = key
	m.noteDraft = ann.Note
	m.tagsDraft = strings.Join(ann.Tags, ", ")
	m.detailRev.Bump()
}

func (m *Module) commitSessionNoteEditor(key string) {
	m.annotStore().SetNote(key, m.noteDraft, parseSessionTags(m.tagsDraft))
	m.annotRev.Add(1)
	m.noteEditingKey = ""
	m.listRev.Bump()
	m.detailRev.Bump()
	m.toast(i18n.T("t_sessions_toast_note_saved"), "", "success")
}

func parseSessionTags(raw string) []string {
	repl := strings.NewReplacer(";", ",", "|", ",", "\n", ",")
	parts := strings.Split(repl.Replace(raw), ",")
	out := make([]string, 0, len(parts))
	seen := map[string]bool{}
	for _, p := range parts {
		t := strings.TrimSpace(p)
		if t == "" {
			continue
		}
		key := strings.ToLower(t)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, uikit.TruncateText(t, 24))
		if len(out) >= 8 {
			break
		}
	}
	return out
}

func recordScopeNote(list []sessions.SessionMeta) string {
	for _, entry := range list {
		if sessions.HasMultipleRecordFiles(entry) {
			return "\n" + i18n.T("t_sessions_record_scope")
		}
	}
	return ""
}
func isDeletableSessionSource(meta sessions.SessionMeta) bool {
	src := strings.TrimSpace(meta.SourcePath)
	if src == "" {
		return false
	}
	if strings.HasPrefix(src, "sqlite:") || strings.HasPrefix(src, "cursor-vscdb:") {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(meta.Format), "aider-md") {
		return false
	}
	return true
}

func (m *Module) findOldDeletableSessions(days int) (candidates []sessions.SessionMeta, skipped int, totalBytes int64) {
	cutoff := time.Now().Add(-time.Duration(days) * 24 * time.Hour).UnixMilli()
	for _, s := range m.allSessions {
		ts := s.LastActiveAt
		if ts <= 0 {
			ts = s.CreatedAt
		}
		if ts <= 0 || ts >= cutoff {
			continue
		}
		if m.isSessionPinned(s.Key) || !isDeletableSessionSource(s) {
			skipped++
			continue
		}
		candidates = append(candidates, s)
		if s.SourceSize > 0 {
			totalBytes += s.SourceSize
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].LastActiveAt < candidates[j].LastActiveAt
	})
	return candidates, skipped, totalBytes
}

func (m *Module) previewAndConfirmOldSessionCleanup(days int) {
	if m.cleanupBusy {
		return
	}
	candidates, skipped, totalBytes := m.findOldDeletableSessions(days)
	if len(candidates) == 0 {
		m.toast(
			i18n.T("t_sessions_cleanup_none_title"),
			i18n.Tf("t_sessions_cleanup_none_desc", i18n.Args{"days": days}),
			"info",
		)
		return
	}

	details := make([]string, 0, 8)
	if skipped > 0 {
		details = append(details, i18n.Tf("t_sessions_cleanup_skipped_note", i18n.Args{"count": skipped}))
	}
	limit := len(candidates)
	if limit > 6 {
		limit = 6
	}
	for i := 0; i < limit; i++ {
		s := candidates[i]
		details = append(details, fmt.Sprintf("%s · %s (%s)",
			firstNonEmpty(s.AgentName, s.AgentID),
			uikit.TruncateText(firstNonEmpty(s.Title, s.SessionID), 42),
			uikit.FormatBytes(s.SourceSize),
		))
	}
	if len(candidates) > limit {
		details = append(details, i18n.Tf("t_sessions_cleanup_more_items", i18n.Args{"count": len(candidates) - limit}))
	}

	candCopy := append([]sessions.SessionMeta(nil), candidates...)
	m.confirm(host.ConfirmSpec{
		Title: i18n.Tf("t_sessions_cleanup_confirm_title", i18n.Args{"days": days}),
		Message: i18n.Tf("t_sessions_cleanup_confirm_msg", i18n.Args{
			"count": len(candCopy),
			"size":  uikit.FormatBytes(totalBytes),
			"days":  days,
		}) + recordScopeNote(candCopy),
		Details:      strings.Join(details, "\n"),
		ConfirmLabel: i18n.Tf("t_sessions_cleanup_confirm_ok", i18n.Args{"count": len(candCopy)}),
		Danger:       true,
		OnConfirm: func() {
			m.executeOldSessionCleanupAsync(candCopy)
		},
	})
}

func (m *Module) executeOldSessionCleanupAsync(candidates []sessions.SessionMeta) {
	if len(candidates) == 0 || m.cleanupBusy {
		return
	}
	if m.isDemo() {
		delKeys := make(map[string]bool, len(candidates))
		for _, c := range candidates {
			delKeys[c.Key] = true
		}
		next := make([]sessions.SessionMeta, 0, len(m.allSessions))
		for _, s := range m.allSessions {
			if !delKeys[s.Key] {
				next = append(next, s)
			}
		}
		m.setAllSessionsLocked(next)
		m.applySessionFilterLocked()
		m.publishSessionsRefreshed(len(m.allSessions))
		m.toast(
			i18n.T("t_sessions_cleanup_done_title"),
			i18n.Tf("t_sessions_cleanup_done_desc", i18n.Args{"deleted": len(candidates), "failed": 0}),
			"success",
		)
		return
	}

	m.cleanupBusy = true
	st := m.store
	go func() {
		deletedKeys := make(map[string]bool, len(candidates))
		deletedList := make([]string, 0, len(candidates))
		failed := 0
		firstFailure := ""
		for _, meta := range candidates {
			if err := sessions.DeleteSession(meta); err != nil {
				if firstFailure == "" {
					firstFailure = "\n" + i18n.FormatError(err)
				}
				failed++
				continue
			}
			deletedKeys[meta.Key] = true
			deletedList = append(deletedList, meta.Key)
		}
		var (
			bodyProg    sessions.BodyIndexProgress
			hasBodyProg bool
		)
		if len(deletedList) > 0 && st != nil {
			_ = st.DeleteIndexedSessionsBatch(deletedList)
			if prog, perr := st.BodyIndexStats(); perr == nil {
				bodyProg = prog
				hasBodyProg = true
			}
		}
		m.updateUI(func() {
			m.cleanupBusy = false
			if len(deletedKeys) > 0 {
				next := make([]sessions.SessionMeta, 0, len(m.allSessions))
				for _, s := range m.allSessions {
					if !deletedKeys[s.Key] {
						next = append(next, s)
					}
				}
				m.setAllSessionsLocked(next)
				if hasBodyProg {
					m.bodyIndexStats = bodyProg
					m.indexProgRev.Bump()
				}
				if deletedKeys[m.selectedSessionKey] {
					m.detailRunner.Cancel()
					m.selectedSessionKey = ""
					m.sessionDetail = nil
					m.detailLoadedValid = false
					m.detailLoadingActive = false
					m.detailRefreshing = false
				}
				m.applySessionFilterLocked()
				m.publishSessionsRefreshed(len(m.allSessions))
			}
			kind := "success"
			if failed > 0 && len(deletedKeys) > 0 {
				kind = "warning"
			} else if failed > 0 {
				kind = "error"
			}
			m.toast(
				i18n.T("t_sessions_cleanup_done_title"),
				i18n.Tf("t_sessions_cleanup_done_desc", i18n.Args{"deleted": len(deletedKeys), "failed": failed})+firstFailure,
				kind,
			)
		})
	}()
}

// --- Handoff, Resume, Export & Delete ---

func detailSourceOnDisk(target sessions.SessionMeta) (sessions.SessionMeta, error) {
	if isLocalFileSessionSource(target.SourcePath) {
		fi, err := os.Stat(target.SourcePath)
		if err != nil {
			return target, err
		}
		target.SourceSize = fi.Size()
		target.SourceMtime = fi.ModTime().UnixMilli()
	}
	return target, nil
}

const maxFreshDetailRetries = 2

func (m *Module) resolveFreshDetail(detail *sessions.SessionDetail, failTitle string, onReady func(sessions.SessionDetail)) {
	if detail == nil || onReady == nil {
		return
	}
	if m.isDemo() {
		if d, ok := m.demoDetails[detail.Meta.Key]; ok {
			onReady(d)
			return
		}
		onReady(*detail)
		return
	}
	m.resolveFreshDetailTarget(*detail, failTitle, onReady, 0)
}

func (m *Module) resolveFreshDetailTarget(snapshot sessions.SessionDetail, failTitle string, onReady func(sessions.SessionDetail), attempt int) {
	listed, ok := m.FindSession(snapshot.Meta.Key)
	if !ok {
		listed = snapshot.Meta
	}
	displayAtStart := m.sessionDetail
	if cur, ok := m.currentDetailSourceMeta(); ok && cur.Key == listed.Key {
		snapshot = *displayAtStart
	}
	if !isLocalFileSessionSource(listed.SourcePath) && sessionMetaMatchesSource(snapshot.Meta, listed) {
		onReady(snapshot)
		return
	}
	st := m.store
	enableCache := m.cfg().Storage.EnableDetailCache
	if strings.TrimSpace(failTitle) == "" {
		failTitle = i18n.T("t_common_session_load_failed")
	}
	go func() {
		target, err := detailSourceOnDisk(listed)
		fresh := snapshot
		reload := sessionMetaSourceChanged(snapshot.Meta, target)
		if err == nil && reload {
			fresh, err = m.loadDetail(target, st, enableCache)
			normalizeLoadedDetailMeta(&fresh, target)
			if err == nil {
				target, err = detailSourceOnDisk(target)
			}
		}
		m.runOnUI(func() {
			if m.isStopped() {
				return
			}
			if err != nil {
				m.toast(failTitle, i18n.FormatError(err), "error")
				return
			}
			loadedMeta := mergedLoadedSessionMeta(target, fresh.Meta)
			latestMeta, hasLatest := m.FindSession(target.Key)
			curMeta, hasCurDetail := m.currentDetailSourceMeta()
			listChanged := hasLatest && sessionMetaSourceChanged(listed, latestMeta)
			displayChanged := m.sessionDetail != displayAtStart && hasCurDetail && curMeta.Key == target.Key
			if displayChanged && !isLocalFileSessionSource(target.SourcePath) && (!listChanged || sessionMetaMatchesSource(curMeta, latestMeta)) {
				onReady(*m.sessionDetail)
				return
			}
			if listChanged || (displayChanged && sessionMetaSourceChanged(curMeta, loadedMeta)) ||
				(isLocalFileSessionSource(target.SourcePath) && sessionMetaSourceChanged(loadedMeta, target)) {
				if attempt < maxFreshDetailRetries {
					m.resolveFreshDetailTarget(fresh, failTitle, onReady, attempt+1)
				} else {
					m.toast(failTitle, i18n.Tf("t_err_envmgr_changed", i18n.Args{"name": target.SourcePath}), "error")
				}
				return
			}
			if reload && m.selectedSessionKey == target.Key {
				if m.detailLoadingActive && m.detailLoadingMeta.Key == target.Key {
					m.detailRunner.Cancel()
				}
				if m.msgList != nil && m.msgList.Valid() {
					m.msgList.HoldPlace()
				}
				cp := fresh
				m.sessionDetail = &cp
				m.detailLoadedMeta = loadedMeta
				m.detailLoadedValid = true
				m.sessionLoading = false
				m.detailRefreshing = false
				m.detailLoadingActive = false
				m.setRelTimeNow(time.Now())
				m.detailRev.Bump()
			}

			onReady(fresh)
		})
	}()
}

// HandoffToChat navigates to ModuleChat with the latest verified session detail.
func (m *Module) HandoffToChat(detail *sessions.SessionDetail) {
	if detail == nil || m.host == nil {
		return
	}
	m.resolveFreshDetail(detail, i18n.T("t_common_session_load_failed"), func(fresh sessions.SessionDetail) {
		if m.host == nil {
			return
		}
		cp := fresh
		m.host.Navigate(host.ModuleChat, &cp)
	})
}

// ExtractRuleSkillToChat navigates to ModuleChat's Handoff tab preselected for Rule/Skill extraction
// using the latest verified session detail.
func (m *Module) ExtractRuleSkillToChat(detail *sessions.SessionDetail) {
	if detail == nil || m.host == nil {
		return
	}
	m.resolveFreshDetail(detail, i18n.T("t_common_session_load_failed"), func(fresh sessions.SessionDetail) {
		if m.host == nil {
			return
		}
		cp := fresh
		m.host.Navigate(host.ModuleChat, map[string]any{
			"detail":      &cp,
			"initialKind": "rule",
		})
	})
}

func (m *Module) resumeSessionInTerminal(meta sessions.SessionMeta, forceExternal bool) {
	targetEnv := m.envForSessionMeta(meta)
	cmd := effectiveResumeCommand(meta, targetEnv)
	if cmd == "" {
		m.toast(i18n.T("t_sessions_toast_cannot_resume_title"), i18n.T("t_sessions_toast_cannot_resume_desc"), "warning")
		return
	}
	if m.host == nil || m.host.Terminal() == nil {
		m.toast(i18n.T("t_sessions_toast_resume_failed"), "", "error")
		return
	}
	err := m.host.Terminal().Open(host.TerminalLaunchRequest{
		Title:         firstNonEmpty(meta.Title, meta.AgentName+" · "+shortSessionIDTag(meta.SessionID)),
		WorkDir:       meta.ProjectDir,
		Command:       cmd,
		Env:           targetEnv,
		ForceExternal: forceExternal,
		AgentID:       meta.AgentID,
	})
	if err != nil {
		m.toast(i18n.T("t_sessions_toast_resume_failed"), i18n.FormatError(err), "error")
		return
	}
	if forceExternal || !m.cfg().PreferEmbeddedTerminal() {
		m.toast(i18n.T("t_sessions_toast_resumed_external"), cmd, "success")
	} else {
		m.toast(i18n.T("t_sessions_toast_resumed_embedded"), cmd, "success")
	}
}

func (m *Module) resolveExportDir() string {
	if dir := strings.TrimSpace(m.exportDirOverride); dir != "" {
		return dir
	}
	dir, err := os.UserHomeDir()
	if err != nil {
		dir = appcfg.TempDir()
	}
	return filepath.Join(dir, "Downloads")
}

func (m *Module) exportSessionMarkdown(detail sessions.SessionDetail) {
	m.resolveFreshDetail(&detail, i18n.T("t_sessions_toast_export_failed"), func(fresh sessions.SessionDetail) {
		m.writeExportedMarkdown(fresh)
	})
}

func (m *Module) writeExportedMarkdown(detail sessions.SessionDetail) {
	cfg := m.cfg()
	loc := cfg.EffectiveLocation()
	md := sessions.ExportMarkdownInLocation(detail, loc, cfg.NormalizedTimeZone())
	if m.isDemo() {
		m.toast(i18n.T("t_sessions_toast_demo_mode"), i18n.Tn("t_sessions_toast_demo_exported_md", len(md), nil), "success")
		return
	}
	outName := fmt.Sprintf("session_%s_%s.md", detail.Meta.AgentID, uikit.TruncateText(detail.Meta.SessionID, 12))
	outName = strings.NewReplacer("/", "_", `\`, "_", ":", "_", " ", "_").Replace(outName)
	outPath := filepath.Join(m.resolveExportDir(), outName)
	go func() {
		_ = os.MkdirAll(filepath.Dir(outPath), 0o755)
		werr := os.WriteFile(outPath, []byte(md), 0o644)
		m.runOnUI(func() {
			if werr != nil {
				m.toast(i18n.T("t_sessions_toast_export_failed"), i18n.FormatError(werr), "error")
				return
			}
			m.toast(i18n.T("t_sessions_toast_exported_md"), outPath, "success")
		})
	}()
}

func (m *Module) exportSessionJSON(detail sessions.SessionDetail) {
	m.resolveFreshDetail(&detail, i18n.T("t_sessions_toast_export_failed"), func(fresh sessions.SessionDetail) {
		m.writeExportedJSON(fresh)
	})
}

func (m *Module) writeExportedJSON(detail sessions.SessionDetail) {
	raw, err := sessions.ExportJSON(detail)
	if err != nil {
		m.toast(i18n.T("t_sessions_toast_export_failed"), i18n.FormatError(err), "error")
		return
	}
	if m.isDemo() {
		m.toast(
			i18n.T("t_sessions_toast_demo_mode"),
			i18n.Tf("t_sessions_toast_demo_exported_json", i18n.Args{"bytes": len(raw)}),
			"success",
		)
		return
	}
	outName := fmt.Sprintf("session_%s_%s.json", detail.Meta.AgentID, uikit.TruncateText(detail.Meta.SessionID, 12))
	outName = strings.NewReplacer("/", "_", `\`, "_", ":", "_", " ", "_").Replace(outName)
	outPath := filepath.Join(m.resolveExportDir(), outName)
	go func() {
		_ = os.MkdirAll(filepath.Dir(outPath), 0o755)
		werr := os.WriteFile(outPath, raw, 0o644)
		m.runOnUI(func() {
			if werr != nil {
				m.toast(i18n.T("t_sessions_toast_export_failed"), i18n.FormatError(werr), "error")
				return
			}
			m.toast(i18n.T("t_sessions_toast_exported_json"), outPath, "success")
		})
	}()
}

func (m *Module) deleteSessionAsync(meta sessions.SessionMeta) {
	if m.isDemo() {
		next := make([]sessions.SessionMeta, 0, len(m.allSessions))
		for _, s := range m.allSessions {
			if s.Key != meta.Key {
				next = append(next, s)
			}
		}
		m.setAllSessionsLocked(next)
		m.applySessionFilterLocked()
		m.sessionDetail = nil
		m.selectedSessionKey = ""
		m.publishSessionsRefreshed(len(m.allSessions))
		m.toast(i18n.T("t_sessions_toast_demo_mode"), i18n.T("t_sessions_toast_demo_deleted"), "info")
		return
	}
	opLabel := i18n.T("t_sessions_op_delete_session")
	st := m.store
	go func() {
		err := sessions.DeleteSession(meta)
		if err != nil {
			err = filelock.WrapIfLocked(meta.SourcePath, opLabel, err)
		}
		var (
			bodyProg    sessions.BodyIndexProgress
			hasBodyProg bool
		)
		if err == nil && st != nil {
			_ = st.DeleteIndexedSession(meta.Key)
			if prog, perr := st.BodyIndexStats(); perr == nil {
				bodyProg = prog
				hasBodyProg = true
			}
		}
		m.updateUI(func() {
			if err != nil {
				m.handlePossibleFileLockError(err, meta.SourcePath, opLabel, func() error {
					return sessions.DeleteSession(meta)
				})
				return
			}
			next := make([]sessions.SessionMeta, 0, len(m.allSessions))
			for _, s := range m.allSessions {
				if s.Key != meta.Key {
					next = append(next, s)
				}
			}
			m.setAllSessionsLocked(next)
			if hasBodyProg {
				m.bodyIndexStats = bodyProg
				m.indexProgRev.Bump()
			}
			m.applySessionFilterLocked()
			if m.selectedSessionKey == meta.Key {
				m.detailRunner.Cancel()
				m.selectedSessionKey = ""
				m.sessionDetail = nil
				m.detailLoadedValid = false
				m.detailLoadingActive = false
				m.detailRefreshing = false
			}
			m.publishSessionsRefreshed(len(m.allSessions))
			m.toast(i18n.T("t_sessions_toast_deleted"), filepath.Base(meta.SourcePath), "success")
		})
	}()
}

// --- Pure helper utilities ---

func matchesEnvFilter(envID, filter string) bool {
	f := strings.ToLower(strings.TrimSpace(filter))
	if f == "" || f == "all" {
		return true
	}
	id := strings.ToLower(strings.TrimSpace(envID))
	switch f {
	case "windows":
		return id == "windows" || (!strings.HasPrefix(id, "wsl:") && !strings.HasPrefix(id, "ssh:"))
	case "wsl":
		return strings.HasPrefix(id, "wsl:")
	case "ssh":
		return strings.HasPrefix(id, "ssh:")
	default:
		return id == f
	}
}

func isWSLEnvID(envID string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(envID)), "wsl:")
}

func matchesSessionAgentFilter(agentID, filter string) bool {
	f := strings.ToLower(strings.TrimSpace(filter))
	if f == "" || f == "all" {
		return true
	}
	id := strings.ToLower(strings.TrimSpace(agentID))
	if id == f {
		return true
	}
	if (f == "grokbuild" && id == "grok") || (f == "grok" && id == "grokbuild") {
		return true
	}
	return false
}

func filterValue(v string) string {
	if v == "" || v == "all" {
		return ""
	}
	return v
}

func equalPath(a, b string) bool {
	sa := strings.TrimSpace(a)
	sb := strings.TrimSpace(b)
	if sa == "" || sb == "" {
		return sa == sb
	}
	if dA, uA, okA := envscan.ToWSLUnixPath(sa); okA {
		dB, uB, okB := envscan.ToWSLUnixPath(sb)
		if !okB {
			return false
		}
		return strings.EqualFold(dA, dB) && path.Clean(uA) == path.Clean(uB)
	}
	if _, _, okB := envscan.ToWSLUnixPath(sb); okB {
		return false
	}
	ca := strings.TrimRight(filepath.ToSlash(filepath.Clean(sa)), "/")
	cb := strings.TrimRight(filepath.ToSlash(filepath.Clean(sb)), "/")
	return strings.EqualFold(ca, cb)
}

func shortEnvChipLabel(env envscan.Environment) string {
	switch env.Kind {
	case envscan.KindWindows:
		if env.OSVersion != "" {
			return "Windows " + strings.Fields(env.OSVersion)[0]
		}
		return "Windows"
	case envscan.KindWSL:
		name := strings.TrimSpace(env.Distro)
		if name != "" {
			if env.OSVersion != "" && !strings.Contains(strings.ToLower(name), strings.ToLower(env.OSVersion)) {
				name += " " + env.OSVersion
			}
			return "WSL · " + name
		}
		return firstNonEmpty(env.Label, "WSL")
	case envscan.KindSSH:
		if strings.TrimSpace(env.SSHHost) != "" {
			return "SSH · " + env.SSHHost
		}
		return firstNonEmpty(env.Label, "SSH")
	default:
		return firstNonEmpty(env.Label, env.ID)
	}
}

func shortSessionEnvBadge(envID, envLabel string) (label string, isWSL bool) {
	if isWSLEnvID(envID) {
		lbl := strings.TrimSpace(envLabel)
		lbl = strings.TrimSuffix(lbl, " (demo)")
		if lbl == "" {
			parts := strings.Split(envID, ":")
			if len(parts) >= 2 && parts[1] != "" {
				lbl = "WSL · " + parts[1]
			} else {
				lbl = "WSL"
			}
		}
		return lbl, true
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(envID)), "ssh:") {
		return firstNonEmpty(envLabel, "SSH"), true
	}
	lowerLbl := strings.ToLower(envLabel)
	if strings.Contains(lowerLbl, "11") {
		return "Win 11", false
	}
	if strings.Contains(lowerLbl, "10") {
		return "Win 10", false
	}
	return "Win", false
}

func shortAgentName(id string) string {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "claude":
		return "Claude"
	case "claude_desktop":
		return "Claude Desk"
	case "codex":
		return "Codex"
	case "gemini":
		return "Gemini"
	case "grokbuild", "grok":
		return "Grok"
	case "opencode":
		return "OpenCode"
	case "cursor":
		return "Cursor"
	case "kiro":
		return "Kiro"
	case "antigravity":
		return "Antigravity"
	case "copilot":
		return "Copilot"
	case "vscode_copilot":
		return "VS Code"
	case "cline":
		return "Cline"
	case "roo":
		return "Roo"
	case "windsurf":
		return "Windsurf"
	case "aider":
		return "Aider"
	case "goose":
		return "Goose"
	case "hermes":
		return "Hermes"
	case "pi":
		return "Pi"
	case "omp":
		return "OMP"
	case "kimi":
		return "Kimi"
	case "openclaw":
		return "OpenClaw"
	case "kilocode":
		return "Kilo Code"
	case "kilo_cli":
		return "Kilo CLI"
	case "mimo_code":
		return "MiMo Code"
	case "zcode":
		return "ZCode"
	case "zcode_cli":
		return "ZCode CLI"
	case "continue":
		return "Continue"
	case "qwen_code":
		return "Qwen Code"
	case "crush":
		return "Crush"
	case "mcode":
		return "MCode"
	case "mistral_vibe":
		return "Mistral Vibe"
	case "zed":
		return "Zed AI"
	case "dsh":
		return "DSH"
	default:
		if spec, ok := registry.FindSpec(id); ok && strings.TrimSpace(spec.Name) != "" {
			return spec.Name
		}
		return id
	}
}

func matchesSessionMessageQuery(msg sessions.SessionMessage, lowerQuery string) bool {
	if lowerQuery == "" {
		return true
	}
	if strings.Contains(strings.ToLower(msg.PlainText), lowerQuery) {
		return true
	}
	if msg.Meta != nil && strings.Contains(strings.ToLower(msg.Meta.Model), lowerQuery) {
		return true
	}
	for _, blk := range msg.Blocks {
		if strings.Contains(strings.ToLower(blk.Text), lowerQuery) ||
			strings.Contains(strings.ToLower(blk.Title), lowerQuery) ||
			strings.Contains(strings.ToLower(blk.ToolName), lowerQuery) ||
			strings.Contains(strings.ToLower(blk.Detail), lowerQuery) ||
			strings.Contains(strings.ToLower(blk.InputPreview), lowerQuery) ||
			strings.Contains(strings.ToLower(blk.OutputPreview), lowerQuery) {
			return true
		}
		if blk.Diff != nil &&
			(strings.Contains(strings.ToLower(blk.Diff.FilePath), lowerQuery) ||
				strings.Contains(strings.ToLower(blk.Diff.Preview), lowerQuery)) {
			return true
		}
	}
	return false
}

func effectiveResumeCommand(meta sessions.SessionMeta, env envscan.Environment) string {
	if safe := strings.TrimSpace(sessions.BuildSafeResumeCommand(env, meta)); safe != "" {
		return safe
	}
	if cmd := strings.TrimSpace(meta.ResumeCommand); cmd != "" {
		return cmd
	}
	sid := sessions.SanitizeShellToken(meta.SessionID)
	if sid == "" {
		return ""
	}
	specID := meta.AgentID
	if specID == "grok" {
		specID = "grokbuild"
	}
	if spec, ok := registry.FindSpec(specID); ok && strings.TrimSpace(spec.ResumeTemplate) != "" {
		quoted := sessions.QuoteShellArg(env, sid)
		cmd := strings.ReplaceAll(spec.ResumeTemplate, "{{session_id}}", quoted)
		cmd = strings.ReplaceAll(cmd, "{{id}}", quoted)
		return cmd
	}
	return ""
}

// --- Localized Demo Dataset ---

func buildDemoSessions() ([]sessions.SessionMeta, map[string]sessions.SessionDetail) {
	nowMs := time.Now().UnixMilli()
	s1 := sessions.SessionMeta{
		Key:               "windows:claude:demo-s1",
		AgentID:           "claude",
		AgentName:         "Claude Code",
		EnvID:             "windows",
		EnvLabel:          "Windows 11 (24H2)",
		SessionID:         "7f8e9a12-4c3b-4d21-9012-abcdef012345",
		Title:             i18n.T("t_demo_session_s1_title"),
		Summary:           i18n.T("t_demo_session_s1_summary"),
		FirstMessage:      i18n.T("t_demo_session_s1_m1"),
		LastMessage:       i18n.T("t_demo_session_s1_m4_text"),
		LastMessageRole:   "assistant",
		EndStatus:         sessions.SessionStatusCompleted,
		ProjectDir:        `D:\code\ssx\agent_deck`,
		Model:             "claude-sonnet-4-5-20250929",
		CreatedAt:         nowMs - 3600*1000*2,
		LastActiveAt:      nowMs - 35*1000,
		MessageCount:      4,
		TotalInputTokens:  18420,
		TotalOutputTokens: 3910,
		SourcePath:        `C:\Users\demo\.claude\projects\d-code-ssx-agent-deck\7f8e9a12.jsonl`,
		ResumeCommand:     "claude --resume 7f8e9a12-4c3b-4d21-9012-abcdef012345",
		Format:            "jsonl",
	}
	s2 := sessions.SessionMeta{
		Key:               "windows:codex:demo-s2",
		AgentID:           "codex",
		AgentName:         "Codex CLI",
		EnvID:             "windows",
		EnvLabel:          "Windows 11 (24H2)",
		SessionID:         "0195b8f0-1122-7abc-9900-112233445566",
		Title:             i18n.T("t_demo_session_s2_title"),
		Summary:           i18n.T("t_demo_session_s2_summary"),
		FirstMessage:      i18n.T("t_demo_session_s2_c1"),
		LastMessage:       i18n.T("t_demo_session_s2_c2_text"),
		LastMessageRole:   "assistant",
		EndStatus:         sessions.SessionStatusCompleted,
		ProjectDir:        `D:\code\ssx\agent_deck`,
		Model:             "gpt-5.4",
		CreatedAt:         nowMs - 3600*1000*5,
		LastActiveAt:      nowMs - 12*60*1000,
		MessageCount:      3,
		TotalInputTokens:  12340,
		TotalOutputTokens: 2180,
		SourcePath:        `C:\Users\demo\.codex\sessions\2026\12\03\rollout-0195b8f0.jsonl`,
		ResumeCommand:     "codex resume 0195b8f0-1122-7abc-9900-112233445566",
		Format:            "jsonl",
	}
	s3 := sessions.SessionMeta{
		Key:               "wsl:ubuntu-24.04:demo:claude:demo-s3",
		AgentID:           "claude",
		AgentName:         "Claude Code",
		EnvID:             "wsl:ubuntu-24.04:demo",
		EnvLabel:          "WSL · Ubuntu 24.04 (demo)",
		SessionID:         "wsl-9921-abcd",
		Title:             i18n.T("t_demo_session_s3_title"),
		Summary:           i18n.T("t_demo_session_s3_summary"),
		FirstMessage:      i18n.T("t_demo_session_s3_w1"),
		LastMessage:       i18n.T("t_demo_session_s3_w2"),
		LastMessageRole:   "assistant",
		EndStatus:         sessions.SessionStatusToolPending,
		ProjectDir:        "/home/demo/projects/relay",
		Model:             "claude-opus-4-1",
		CreatedAt:         nowMs - 3600*1000*14,
		LastActiveAt:      nowMs - 3600*1000*4,
		MessageCount:      2,
		TotalInputTokens:  9200,
		TotalOutputTokens: 1640,
		SourcePath:        `\\wsl.localhost\Ubuntu-24.04\home\demo\.claude\projects\-home-demo-projects-relay\wsl-9921-abcd.jsonl`,
		ResumeCommand:     "claude --resume wsl-9921-abcd",
		Format:            "jsonl",
	}
	s5 := sessions.SessionMeta{
		Key:               "wsl:debian:demo:codex:demo-s5",
		AgentID:           "codex",
		AgentName:         "Codex CLI",
		EnvID:             "wsl:debian:demo",
		EnvLabel:          "WSL · Debian 12 (demo)",
		SessionID:         "deb-20261203-09",
		Title:             i18n.T("t_demo_session_s5_title"),
		Summary:           i18n.T("t_demo_session_s5_summary"),
		FirstMessage:      i18n.T("t_demo_session_s5_d1"),
		LastMessage:       i18n.T("t_demo_session_s5_d2"),
		LastMessageRole:   "assistant",
		EndStatus:         sessions.SessionStatusInterrupted,
		ProjectDir:        "/home/demo/srv/gateway",
		Model:             "gpt-5.4",
		CreatedAt:         nowMs - 3600*1000*18,
		LastActiveAt:      nowMs - 3600*1000*6,
		MessageCount:      2,
		TotalInputTokens:  8120,
		TotalOutputTokens: 1510,
		SourcePath:        `\\wsl.localhost\Debian\home\demo\.codex\sessions\2026\12\03\rollout-deb-09.jsonl`,
		ResumeCommand:     "codex resume deb-20261203-09",
		Format:            "jsonl",
	}
	s4 := sessions.SessionMeta{
		Key:               "windows:gemini:demo-s4",
		AgentID:           "gemini",
		AgentName:         "Gemini CLI",
		EnvID:             "windows",
		EnvLabel:          "Windows 11 (24H2)",
		SessionID:         "gem-20261203-01",
		Title:             i18n.T("t_demo_session_s4_title"),
		Summary:           i18n.T("t_demo_session_s4_summary"),
		FirstMessage:      i18n.T("t_demo_session_s4_g1"),
		LastMessage:       i18n.T("t_demo_session_s4_g2"),
		LastMessageRole:   "assistant",
		EndStatus:         sessions.SessionStatusCompleted,
		ProjectDir:        `D:\code\ssx\llysc`,
		Model:             "gemini-2.5-pro",
		CreatedAt:         nowMs - 3600*1000*26,
		LastActiveAt:      nowMs - 3600*1000*28,
		MessageCount:      2,
		TotalInputTokens:  7610,
		TotalOutputTokens: 1420,
		SourcePath:        `C:\Users\demo\.gemini\tmp\llysc\chats\session-gem-01.jsonl`,
		ResumeCommand:     "gemini --resume gem-20261203-01",
		Format:            "jsonl",
	}

	s1m1 := i18n.T("t_demo_session_s1_m1")
	s1m3 := i18n.T("t_demo_session_s1_m3")
	details := map[string]sessions.SessionDetail{
		s1.Key: {
			Meta: s1,
			Turns: []sessions.TurnAnchor{
				{TurnID: "t1", MessageIndex: 0, Title: i18n.T("t_demo_session_s1_t1"), Timestamp: s1.CreatedAt},
				{TurnID: "t2", MessageIndex: 2, Title: i18n.T("t_demo_session_s1_t2"), Timestamp: s1.LastActiveAt - 600*1000},
			},
			Messages: []sessions.SessionMessage{
				{
					ID: "m1", TurnID: "t1", Role: "user", Timestamp: s1.CreatedAt,
					PlainText: s1m1,
					Blocks:    []sessions.SessionBlock{{Type: sessions.BlockText, Text: s1m1}},
				},
				{
					ID: "m2", TurnID: "t1", Role: "assistant", Timestamp: s1.CreatedAt + 12000,
					Meta: &sessions.MessageMeta{Model: "claude-sonnet-4-5-20250929", InputTokens: 9120, OutputTokens: 1890, CacheReadTokens: 6400, StopReason: "end_turn"},
					Blocks: []sessions.SessionBlock{
						{
							Type:    sessions.BlockThinking,
							Summary: i18n.T("t_demo_session_s1_thinking_summary"),
							Text:    i18n.T("t_demo_session_s1_thinking_text"),
						},
						{
							Type:         sessions.BlockToolCall,
							CallID:       "call_edit_01",
							ToolName:     "Edit",
							ToolKind:     sessions.ToolEdit,
							Title:        "internal/gateway/translate_anthropic_responses.go",
							Detail:       i18n.T("t_demo_session_s1_tool1_detail"),
							InputPreview: "AnthropicToOpenAIResponsesReq / StreamOpenAIResponsesToAnthropic",
							Status:       "ok",
							Diff:         &sessions.DiffSummary{FilePath: "internal/gateway/translate_anthropic_responses.go", Added: 148, Removed: 12},
						},
						{
							Type: sessions.BlockText,
							Text: i18n.T("t_demo_session_s1_m2_text"),
						},
					},
				},
				{
					ID: "m3", TurnID: "t2", Role: "user", Timestamp: s1.LastActiveAt - 600*1000,
					PlainText: s1m3,
					Blocks:    []sessions.SessionBlock{{Type: sessions.BlockText, Text: s1m3}},
				},
				{
					ID: "m4", TurnID: "t2", Role: "assistant", Timestamp: s1.LastActiveAt,
					Meta: &sessions.MessageMeta{Model: "claude-sonnet-4-5-20250929", InputTokens: 9300, OutputTokens: 2020, StopReason: "end_turn"},
					Blocks: []sessions.SessionBlock{
						{
							Type:          sessions.BlockToolCall,
							CallID:        "call_shell_02",
							ToolName:      "Bash",
							ToolKind:      sessions.ToolShell,
							Title:         "go test -v -count=1 ./internal/gateway",
							OutputPreview: "PASS\nok\tagent_deck/internal/gateway\t0.058s (8/8 passed)",
							Status:        "ok",
							DurationMs:    58,
						},
						{
							Type: sessions.BlockText,
							Text: i18n.T("t_demo_session_s1_m4_text"),
						},
					},
				},
			},
		},
		s2.Key: {
			Meta: s2,
			Turns: []sessions.TurnAnchor{
				{TurnID: "t1", MessageIndex: 0, Title: i18n.T("t_demo_session_s2_t1"), Timestamp: s2.CreatedAt},
			},
			Messages: []sessions.SessionMessage{
				{
					ID: "c1", TurnID: "t1", Role: "user", Timestamp: s2.CreatedAt,
					Blocks: []sessions.SessionBlock{{Type: sessions.BlockText, Text: i18n.T("t_demo_session_s2_c1")}},
				},
				{
					ID: "c2", TurnID: "t1", Role: "assistant", Timestamp: s2.LastActiveAt,
					Meta: &sessions.MessageMeta{Model: "gpt-5.4", InputTokens: 12340, OutputTokens: 2180, ReasoningTokens: 540},
					Blocks: []sessions.SessionBlock{
						{
							Type:    sessions.BlockThinking,
							Summary: i18n.T("t_demo_session_s2_thinking_summary"),
							Text:    i18n.T("t_demo_session_s2_thinking_text"),
						},
						{
							Type:     sessions.BlockToolCall,
							CallID:   "fc_patch_01",
							ToolName: "apply_patch",
							ToolKind: sessions.ToolEdit,
							Title:    "internal/filelock/filelock_windows.go",
							Status:   "ok",
							Diff:     &sessions.DiffSummary{FilePath: "internal/filelock/filelock_windows.go", Added: 215, Removed: 0},
						},
						{
							Type: sessions.BlockText,
							Text: i18n.T("t_demo_session_s2_c2_text"),
						},
					},
				},
			},
		},
		s3.Key: {
			Meta:  s3,
			Turns: []sessions.TurnAnchor{{TurnID: "t1", MessageIndex: 0, Title: i18n.T("t_demo_session_s3_t1"), Timestamp: s3.CreatedAt}},
			Messages: []sessions.SessionMessage{
				{ID: "w1", TurnID: "t1", Role: "user", Timestamp: s3.CreatedAt, Blocks: []sessions.SessionBlock{{Type: sessions.BlockText, Text: i18n.T("t_demo_session_s3_w1")}}},
				{ID: "w2", TurnID: "t1", Role: "assistant", Timestamp: s3.LastActiveAt, Meta: &sessions.MessageMeta{Model: "claude-opus-4-1", InputTokens: 9200, OutputTokens: 1640}, Blocks: []sessions.SessionBlock{{Type: sessions.BlockText, Text: i18n.T("t_demo_session_s3_w2")}}},
			},
		},
		s4.Key: {
			Meta:  s4,
			Turns: []sessions.TurnAnchor{{TurnID: "t1", MessageIndex: 0, Title: i18n.T("t_demo_session_s4_t1"), Timestamp: s4.CreatedAt}},
			Messages: []sessions.SessionMessage{
				{ID: "g1", TurnID: "t1", Role: "user", Timestamp: s4.CreatedAt, Blocks: []sessions.SessionBlock{{Type: sessions.BlockText, Text: i18n.T("t_demo_session_s4_g1")}}},
				{ID: "g2", TurnID: "t1", Role: "assistant", Timestamp: s4.LastActiveAt, Meta: &sessions.MessageMeta{Model: "gemini-2.5-pro", InputTokens: 7610, OutputTokens: 1420}, Blocks: []sessions.SessionBlock{{Type: sessions.BlockText, Text: i18n.T("t_demo_session_s4_g2")}}},
			},
		},
		s5.Key: {
			Meta:  s5,
			Turns: []sessions.TurnAnchor{{TurnID: "t1", MessageIndex: 0, Title: i18n.T("t_demo_session_s5_t1"), Timestamp: s5.CreatedAt}},
			Messages: []sessions.SessionMessage{
				{ID: "d1", TurnID: "t1", Role: "user", Timestamp: s5.CreatedAt, Blocks: []sessions.SessionBlock{{Type: sessions.BlockText, Text: i18n.T("t_demo_session_s5_d1")}}},
				{ID: "d2", TurnID: "t1", Role: "assistant", Timestamp: s5.LastActiveAt, Meta: &sessions.MessageMeta{Model: "gpt-5.4", InputTokens: 8120, OutputTokens: 1510}, Blocks: []sessions.SessionBlock{{Type: sessions.BlockText, Text: i18n.T("t_demo_session_s5_d2")}}},
			},
		},
	}

	return []sessions.SessionMeta{s1, s2, s3, s5, s4}, details
}
