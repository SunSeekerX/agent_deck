package gateway

import (
	"context"
	"errors"
	"net/http"
	"sync"
)

var errGatewayStopping = errors.New("request canceled by gateway shutdown")

type serverRun struct {
	ctx       context.Context
	cancel    context.CancelCauseFunc
	mu        sync.Mutex
	stopping  bool
	handlers  sync.WaitGroup
	serveDone chan struct{}
}

func newServerRun() *serverRun {
	ctx, cancel := context.WithCancelCause(context.Background())
	return &serverRun{ctx: ctx, cancel: cancel, serveDone: make(chan struct{})}
}

func (run *serverRun) handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		run.mu.Lock()
		if run.stopping {
			run.mu.Unlock()
			writeJSONError(w, http.StatusServiceUnavailable, "Gateway is stopping")
			return
		}
		run.handlers.Add(1)
		run.mu.Unlock()
		defer run.handlers.Done()
		next.ServeHTTP(w, r)
	})
}

func (run *serverRun) stopAccepting() {
	run.mu.Lock()
	run.stopping = true
	run.mu.Unlock()
}

func (s *Server) recordRequestLog(ctx context.Context, entry RequestLog) {
	if errors.Is(context.Cause(ctx), errGatewayStopping) {
		entry.StatusCode = http.StatusServiceUnavailable
		entry.ErrorMsg = errGatewayStopping.Error()
	}
	s.recordLog(entry)
}
