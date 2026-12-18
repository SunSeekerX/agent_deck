// Package instance coordinates launches without storing locks outside the data directory.
package instance

import (
	"sync"

	"agent_deck/internal/kit/applog"
)

type Launch struct {
	Args       []string `json:"args"`
	WorkingDir string   `json:"workingDir"`
}

type Broker struct {
	mu           sync.Mutex
	handler      func(Launch)
	pending      []Launch
	dispatching  bool
	closed       bool
	stopPipe     func()
	stop         func()
	stopPipeOnce sync.Once
	once         sync.Once
}

// SetHandler drains launches received while the main window was being initialized.
func (b *Broker) SetHandler(handler func(Launch)) {
	if b == nil || handler == nil {
		return
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.handler = handler
	start := len(b.pending) > 0 && !b.dispatching
	if start {
		b.dispatching = true
	}
	b.mu.Unlock()
	if start {
		go b.dispatch()
	}
}

func (b *Broker) accept(launch Launch) bool {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return false
	}
	if len(b.pending) >= 32 {
		b.mu.Unlock()
		return false
	}
	b.pending = append(b.pending, launch)
	start := b.handler != nil && !b.dispatching
	if start {
		b.dispatching = true
	}
	b.mu.Unlock()
	if start {
		go b.dispatch()
	}
	return true
}

func (b *Broker) dispatch() {
	defer applog.Recover("instance", "launch_dispatch", nil)
	defer func() {
		b.mu.Lock()
		b.dispatching = false
		restart := !b.closed && b.handler != nil && len(b.pending) > 0
		if restart {
			b.dispatching = true
		}
		b.mu.Unlock()
		if restart {
			go b.dispatch()
		}
	}()
	for {
		b.mu.Lock()
		if b.closed || b.handler == nil || len(b.pending) == 0 {
			b.mu.Unlock()
			return
		}
		launch, handler := b.pending[0], b.handler
		b.pending[0] = Launch{}
		b.pending = b.pending[1:]
		b.mu.Unlock()
		handler(launch)
	}
}

// StopAccepting closes the launch IPC pipe while keeping the single-instance
// mutex held until Close() runs at process exit.
func (b *Broker) StopAccepting() {
	if b == nil {
		return
	}
	b.stopPipeOnce.Do(func() {
		b.mu.Lock()
		b.pending = nil
		b.handler = nil
		b.mu.Unlock()
		if b.stopPipe != nil {
			b.stopPipe()
		}
	})
}

func (b *Broker) Close() {
	if b == nil {
		return
	}
	b.StopAccepting()
	b.once.Do(func() {
		b.mu.Lock()
		b.closed = true
		b.pending = nil
		b.handler = nil
		b.mu.Unlock()
		if b.stop != nil {
			b.stop()
		}
	})
}
