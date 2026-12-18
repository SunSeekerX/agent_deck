package uikit

import (
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var (
	uiRevOnce      sync.Once
	uiRevSig       *ui.Signal[uint64]
	overlayRevOnce sync.Once
	overlayRevSig  *ui.Signal[uint64]
	chromeRev      Rev
	queryRev       Rev
	batchMu        sync.Mutex
	batchDepth     int
	batchPending   bool
	batchScoped    bool
	pendingRevs    map[*Rev]struct{}
)

// Rev is a lightweight scoped reactive revision signal for a single module or UI sub-region.
// Zero value is ready to use; bumping a Rev wakes ONLY bindings subscribed to this Rev
// without triggering global UIRev crosstalk across unrelated modules or chrome.
type Rev struct {
	once sync.Once
	sig  *ui.Signal[uint64]
}

// Signal returns the underlying MyGo signal, initialized lazily on first use.
func (r *Rev) Signal() *ui.Signal[uint64] {
	r.once.Do(func() {
		r.sig = ui.NewSignal[uint64](0)
	})
	return r.sig
}

// Get subscribes the current reactive binding ONLY to this scoped Rev.
func (r *Rev) Get() uint64 {
	return r.Signal().Get()
}

// Track subscribes the current semantic DynamicOn key or binding to this scoped Rev as well
// as global UIRev (so legacy/shell/test BumpUI calls still re-check the semantic key, while
// scoped r.Bump() updates never wake unrelated modules).
func (r *Rev) Track() {
	_ = r.Signal().Get()
	_ = UIRev().Get()
}

// Peek reads the revision without creating a reactive dependency.
func (r *Rev) Peek() uint64 {
	return r.Signal().Peek()
}

// Bump increments this scoped Rev (coalesced inside BatchUI) without bumping global UIRev.
func (r *Rev) Bump() {
	if r == nil {
		return
	}
	batchMu.Lock()
	if batchDepth > 0 {
		batchScoped = true
		if pendingRevs == nil {
			pendingRevs = make(map[*Rev]struct{}, 4)
		}
		pendingRevs[r] = struct{}{}
		batchMu.Unlock()
		return
	}
	batchMu.Unlock()
	sig := r.Signal()
	sig.Set(sig.Peek() + 1)
	bumpOverlayWake()
}

// Action wraps a UI interaction handler so mutations inside fn coalesce into a single r.Bump()
// without waking unrelated modules via global UIRev.
func (r *Rev) Action(fn func()) func() {
	if fn == nil {
		return nil
	}
	return func() {
		BatchUI(func() {
			fn()
			r.Bump()
		})
	}
}

// BatchAction wraps a UI interaction handler so mutations coalesce into bumping only revs.
func BatchAction(fn func(), revs ...*Rev) func() {
	if fn == nil {
		return nil
	}
	return func() {
		BatchUI(func() {
			fn()
			for _, r := range revs {
				r.Bump()
			}
		})
	}
}

// UIRev returns the shared global revision signal used for cross-cutting shell updates
// (theme/locale/global refresh) and legacy fallback callers.
func UIRev() *ui.Signal[uint64] {
	uiRevOnce.Do(func() {
		uiRevSig = ui.NewSignal[uint64](0)
	})
	return uiRevSig
}

// OverlayWakeRev returns a dedicated ultra-lightweight revision signal subscribed ONLY by
// Shell's unified overlay IsOpen gates. It increments whenever any scoped Rev or UIRev flushes,
// so any module opening/closing a dialog via its private scoped Rev wakes Shell's overlay host
// on the exact same click frame (<1ms) without waking unrelated modules via global UIRev.
func OverlayWakeRev() *ui.Signal[uint64] {
	overlayRevOnce.Do(func() {
		overlayRevSig = ui.NewSignal[uint64](0)
	})
	return overlayRevSig
}

func bumpOverlayWake() {
	if overlayRevSig == nil {
		return
	}
	overlayRevSig.Set(overlayRevSig.Peek() + 1)
}

// ChromeRev returns the dedicated revision signal for Shell chrome (sidebar badges, status bar, top bar).
func ChromeRev() *Rev { return &chromeRev }

// BumpChrome marks Shell chrome (badges/status/top bar) dirty without waking unrelated modules.
func BumpChrome() { chromeRev.Bump() }

// TrackChrome subscribes a Shell chrome DynamicOn key to ChromeRev and global UIRev.
func TrackChrome() { chromeRev.Track() }

// QueryRev returns the dedicated revision signal for the TopBar global search query.
func QueryRev() *Rev { return &queryRev }

// BumpQuery marks the TopBar global search query dirty without waking unrelated modules or chrome.
func BumpQuery() { queryRev.Bump() }

// TrackQuery subscribes a module search filter to QueryRev and global UIRev.
func TrackQuery() { queryRev.Track() }

// MarkScopedUpdate informs an enclosing RunCoalescedUI batch that native ui.Signal writes
// already notified exact subscribers, suppressing a redundant global UIRev bump.
func MarkScopedUpdate() {
	batchMu.Lock()
	if batchDepth > 0 {
		batchScoped = true
		batchMu.Unlock()
		return
	}
	batchMu.Unlock()
	bumpOverlayWake()
}

// BumpUI increments the shared global revision signal (must be called on the UI thread).
// Inside BatchUI, multiple calls are coalesced into a single signal update on outermost exit.
func BumpUI() {
	batchMu.Lock()
	if batchDepth > 0 {
		batchPending = true
		batchMu.Unlock()
		return
	}
	batchMu.Unlock()
	sig := UIRev()
	sig.Set(sig.Peek() + 1)
	bumpOverlayWake()
}

// BatchUI runs fn on the UI thread and coalesces all nested BumpUI and Rev.Bump calls
// into at most one signal write per affected signal on outermost exit.
func BatchUI(fn func()) {
	if fn == nil {
		return
	}
	batchMu.Lock()
	batchDepth++
	batchMu.Unlock()
	defer func() {
		batchMu.Lock()
		batchDepth--
		var (
			flushGlobal bool
			flushScoped bool
			revs        map[*Rev]struct{}
		)
		if batchDepth == 0 {
			flushGlobal = batchPending
			flushScoped = batchScoped
			batchPending = false
			batchScoped = false
			revs = pendingRevs
			pendingRevs = nil
		}
		batchMu.Unlock()
		for r := range revs {
			sig := r.Signal()
			sig.Set(sig.Peek() + 1)
		}
		if flushGlobal {
			sig := UIRev()
			sig.Set(sig.Peek() + 1)
		}
		if flushGlobal || flushScoped || len(revs) > 0 {
			bumpOverlayWake()
		}
	}()
	fn()
}

// RunCoalescedUI runs fn inside BatchUI. If fn bumped any scoped Rev (or called MarkScopedUpdate),
// ONLY those scoped signals are flushed (zero global UIRev crosstalk). Otherwise it falls back
// to bumping global UIRev once for backwards compatibility with callers that only mutate struct fields.
func RunCoalescedUI(fn func()) {
	if fn == nil {
		return
	}
	BatchUI(func() {
		batchMu.Lock()
		prevScoped := batchScoped
		prevGlobal := batchPending
		batchScoped = false
		batchMu.Unlock()
		fn()
		batchMu.Lock()
		if !batchScoped && !batchPending {
			batchPending = true
		} else if prevGlobal {
			batchPending = true
		}
		if prevScoped {
			batchScoped = true
		}
		batchMu.Unlock()
	})
}

// Action wraps a UI interaction handler so non-signal state mutations automatically trigger one coalesced BumpUI.
// Prefer (*Rev).Action or native ui.Signal handlers inside vertical modules for zero cross-module wakeups.
func Action(fn func()) func() {
	if fn == nil {
		return nil
	}
	return func() {
		RunCoalescedUI(fn)
	}
}

// SizeAttr returns a combined Width+Height style attribute.
func SizeAttr(w, h float32) s.Attr {
	return s.Of(s.Width(w), s.Height(h))
}

// Image renders any ui.ImageSource (including *ui.Bitmap, *ui.SVG, or interface values)
// with a zero-overhead fast path for concrete *ui.Bitmap and *ui.SVG values.
func Image(src ui.ImageSource) *ui.ImageElement {
	switch v := src.(type) {
	case *ui.Bitmap:
		return ui.Image(v)
	case *ui.SVG:
		return ui.Image(v)
	default:
		return ui.Image(func() ui.ImageSource { return src })
	}
}

func bindValue[T comparable](ptr *T, onChange ...func(T)) *ui.Signal[T] {
	var initVal T
	if ptr != nil {
		initVal = *ptr
	}
	sig := ui.NewSignal(initVal)
	first := true
	ui.Watch(sig.Get, func(v, _ T) {
		if first {
			first = false
			return
		}
		if ptr != nil {
			*ptr = v
		}
		for _, fn := range onChange {
			if fn != nil {
				fn(v)
			}
		}
	})
	return sig
}

// BindString creates a Signal initialized from *ptr and mirrors subsequent edits back into *ptr.
// Optional onChange callbacks fire after *ptr is updated.
func BindString(ptr *string, onChange ...func(string)) *ui.Signal[string] {
	return bindValue(ptr, onChange...)
}

// BindBool creates a Signal initialized from *ptr and mirrors changes back into *ptr.
func BindBool(ptr *bool, onChange ...func(bool)) *ui.Signal[bool] {
	return bindValue(ptr, onChange...)
}

// BindInt creates a Signal initialized from *ptr and mirrors changes back into *ptr.
func BindInt(ptr *int, onChange ...func(int)) *ui.Signal[int] {
	return bindValue(ptr, onChange...)
}

// BindFloat32 creates a Signal initialized from *ptr and mirrors changes back into *ptr.
func BindFloat32(ptr *float32, onChange ...func(float32)) *ui.Signal[float32] {
	return bindValue(ptr, onChange...)
}

// BindFloat64 creates a Signal initialized from *ptr and mirrors changes back into *ptr.
func BindFloat64(ptr *float64, onChange ...func(float64)) *ui.Signal[float64] {
	return bindValue(ptr, onChange...)
}
