package ui

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo/ui/editor"
)

// A pending UI step is either claimed by the UI or canceled by shutdown.
// Once claimed the result, including the decision to commit, is authoritative.
func (m *Module) editorUIStep(ctx context.Context, fn func() error) error {
	if m.quittingAtomic.Load() {
		return context.Canceled
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var claimed atomic.Bool
	done := make(chan error, 1)
	m.updateUI(func() {
		if !claimed.CompareAndSwap(false, true) {
			return
		}
		if m.quittingAtomic.Load() {
			done <- context.Canceled
			return
		}
		if err := ctx.Err(); err != nil {
			done <- err
			return
		}
		done <- fn()
	})
	select {
	case err := <-done:
		return err
	case <-m.editorStop:
	case <-ctx.Done():
	}
	if !claimed.CompareAndSwap(false, true) {
		return <-done
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return context.Canceled
}

// Editor writes can start in unrelated tabs while a deletion waits.
// Snapshot the channels of already admitted writes instead of racing Add and Wait.
type editorWriteSet struct {
	mu     sync.Mutex
	active map[chan struct{}]struct{}
}

func (w *editorWriteSet) pending() []<-chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]<-chan struct{}, 0, len(w.active))
	for done := range w.active {
		out = append(out, done)
	}
	return out
}

func (w *editorWriteSet) Wait() {
	for _, done := range w.pending() {
		<-done
	}
}

func (m *Module) beginEditorWrite() func() {
	m.editorWrites.Add(1)
	w := &m.codeWS.activeSaveWG
	done := make(chan struct{})
	w.mu.Lock()
	if w.active == nil {
		w.active = make(map[chan struct{}]struct{})
	}
	w.active[done] = struct{}{}
	w.mu.Unlock()
	return func() {
		w.mu.Lock()
		delete(w.active, done)
		m.editorWrites.Add(-1)
		close(done)
		w.mu.Unlock()
	}
}

type editorRevision struct {
	path          string
	tab           *codeEditorTab
	buf           *editor.Buffer
	version       uint64
	save          uint64
	load          uint64
	encoding, eol string
}

func captureEditorRevision(t *codeEditorTab) editorRevision {
	if t == nil {
		return editorRevision{}
	}
	v := editorRevision{path: t.Path, tab: t, buf: t.EditBuf, save: t.saveRevision, load: t.LoadGen, encoding: t.Encoding, eol: t.LineEnding}
	if v.buf != nil {
		v.version = v.buf.Version()
	}
	return v
}

func (v editorRevision) matches(t *codeEditorTab) bool {
	return t == v.tab && (t == nil || (v.path == t.Path && v.buf == t.EditBuf && (v.buf == nil || v.version == v.buf.Version()) &&
		t.saveRevision == v.save && t.LoadGen == v.load && t.Encoding == v.encoding && t.LineEnding == v.eol))
}

var errEditorTargetChanged = errors.New("file changed during the operation; both edits have been kept, please retry")
