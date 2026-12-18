package assistant

import (
	"context"
	"strings"
	"time"

	"agent_deck/internal/drivers/protocols/inference"
)

// ServiceHit contains only the service name and the sanitized address observed on this turn.
type ServiceHit struct {
	Name   string `json:"name"`
	Target string `json:"target"`
}

func (s Source) hit(target, name string) ServiceHit {
	if target == "" {
		if s.Origin == SourceOriginGateway {
			return ServiceHit{}
		}
		target = s.Target
	}
	if name == "" {
		name = s.Provider
		if name == "" {
			name, _, _ = strings.Cut(s.Label, " · ")
		}
	}
	return ServiceHit{Name: name, Target: target}
}

// Publish immutable snapshots. Revisiting a service moves it to the front.
func withLatestHit(hits []ServiceHit, hit ServiceHit) []ServiceHit {
	if hit.Target == "" || (len(hits) != 0 && hits[0] == hit) {
		return hits
	}
	out := make([]ServiceHit, 1, len(hits)+1)
	out[0] = hit
	for _, prev := range hits {
		if prev != hit {
			out = append(out, prev)
		}
	}
	return out
}

func (r *Receipt) setHits(hits []ServiceHit) {
	if len(hits) > 0 {
		r.Services = hits
		r.ModelTarget = hits[0].Target
	}
}

func (s *liveSink) recordService(hit ServiceHit) {
	if hit.Target == "" {
		return
	}
	s.mu.Lock()
	if len(s.services) > 0 && s.services[0] == hit {
		s.mu.Unlock()
		return
	}
	s.services = withLatestHit(s.services, hit)
	s.updatedAt = time.Now()
	s.mu.Unlock()
	if s.onLive != nil {
		s.onLive()
	}
}

func (s Source) runObserved(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks, observe func(ServiceHit)) (inference.TurnResponse, error) {
	if observe == nil {
		return s.RunTurn(ctx, req, cb)
	}
	reported := false
	cb.OnResolved = func(target, name string) {
		reported = true
		observe(s.hit(target, name))
	}
	resp, err := s.RunTurn(ctx, req, cb)
	if !reported && (err == nil || resp.ResolvedTarget != "") {
		observe(s.hit(resp.ResolvedTarget, resp.ResolvedUpstream))
	}
	return resp, err
}
