package registry

import (
	"strings"
	"time"

	envscan "agent_deck/internal/core/env"
)

// Key 标识一个环境内的客户端组；PID 只在该环境内有意义。
func (c AffectedRunningClient) Key() string {
	if c.Env.Kind == "" {
		return c.ID
	}
	return clientReloadEnvironmentKey(c.Env) + "\x00" + c.ID
}

func clientReloadEnvironmentKey(env envscan.Environment) string {
	home := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(env.HomeDir), `\`, "/"), "/")
	id := strings.TrimSpace(env.ID)
	if env.Kind == envscan.KindWindows {
		home, id = strings.ToLower(home), strings.ToLower(id)
	}
	// WSL 用户目录区分大小写，不能与其他 Linux 用户折叠。
	return strings.Join([]string{string(env.Kind), id, strings.ToLower(strings.TrimSpace(env.Distro)), home}, "\x00")
}

func canonicalClientReloadRequest(req ClientReloadRequest) ClientReloadRequest {
	rawID := strings.ToLower(strings.TrimSpace(req.AgentID))
	if rawID == "vscode_claude" || rawID == "claude_vscode" {
		req.SyncVSCodePlugin = true
	}
	if ids := NormalizeTargetToAgentIDs(rawID); len(ids) == 1 {
		req.AgentID = ids[0]
	}
	return req
}

func (r ClientReloadRequest) Key() string {
	r = canonicalClientReloadRequest(r)
	return r.AgentID + "\x00" + clientReloadEnvironmentKey(r.Env)
}

func (p *ClientReloadPlan) ApplyConfirmations() {
	confirmations := p.ConfirmedRequests[:0]
	confirmationIndex := make(map[string]int)
	for _, request := range p.ConfirmedRequests {
		key := request.Key()
		if index, exists := confirmationIndex[key]; exists {
			if request.ChangedAt.After(confirmations[index].ChangedAt) {
				confirmations[index] = request
			}
		} else {
			confirmationIndex[key] = len(confirmations)
			confirmations = append(confirmations, request)
		}
	}
	p.ConfirmedRequests = confirmations
	errors := p.ProbeErrors[:0]
	seen := make(map[string]int)
	for _, issue := range p.ProbeErrors {
		confirmed := false
		for _, request := range p.SourceRequests {
			if request.Key() == issue.Request.Key() && request.ChangedAt.After(issue.Request.ChangedAt) {
				confirmed = true
				break
			}
		}
		for _, request := range p.ConfirmedRequests {
			if request.Key() == issue.Request.Key() && !issue.Request.ChangedAt.After(request.ChangedAt) {
				confirmed = true
				break
			}
		}
		if confirmed {
			continue
		}
		key := issue.Request.Key()
		if index, exists := seen[key]; exists {
			if !issue.Request.ChangedAt.Before(errors[index].Request.ChangedAt) {
				errors[index] = issue
			}
		} else {
			seen[key] = len(errors)
			errors = append(errors, issue)
		}
	}
	p.ProbeErrors = errors
	for i := range p.Clients {
		client := &p.Clients[i]
		for _, request := range p.ConfirmedRequests {
			if request.MatchesClient(*client) && !client.ChangedAt.After(request.ChangedAt) {
				client.ManuallyConfirmed = true
				break
			}
		}
	}
}

// MatchesClient 供待处理队列保留客户端对应的原始请求，包括别名和环境。
func (r ClientReloadRequest) MatchesClient(c AffectedRunningClient) bool {
	if c.Env.Kind != "" && clientReloadEnvironmentKey(r.Env) != clientReloadEnvironmentKey(c.Env) {
		return false
	}
	for _, id := range NormalizeTargetToAgentIDs(r.AgentID) {
		if strings.EqualFold(id, c.AgentID) {
			return true
		}
	}
	return false
}

func cloneAffectedClient(c AffectedRunningClient) AffectedRunningClient {
	c.PIDs = append([]int(nil), c.PIDs...)
	starts := make(map[int]time.Time, len(c.PIDStartTimes))
	for pid, st := range c.PIDStartTimes {
		starts[pid] = st
	}
	c.PIDStartTimes = starts
	filetimes := make(map[int]uint64, len(c.PIDFiletimes))
	for pid, ft := range c.PIDFiletimes {
		filetimes[pid] = ft
	}
	c.PIDFiletimes = filetimes
	return c
}

func cacheReloadProcessSnapshots(probe ClientReloadEnv) ClientReloadEnv {
	if probe.ListProcesses == nil {
		return probe
	}
	type snapshot struct {
		processes []ProcessRecord
		err       error
	}
	cache := make(map[string]snapshot)
	list := probe.ListProcesses
	probe.ListProcesses = func(env envscan.Environment) ([]ProcessRecord, error) {
		key := clientReloadEnvironmentKey(env)
		if cached, ok := cache[key]; ok {
			return cached.processes, cached.err
		}
		processes, err := list(env)
		cache[key] = snapshot{processes, err}
		return processes, err
	}
	return probe
}
