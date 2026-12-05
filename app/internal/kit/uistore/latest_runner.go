package uistore

import (
	"context"
	"sync"
)

// LatestRunner 治理“仅保留最新一次异步任务”的生命周期：
// 新任务启动或显式 Cancel/Invalidate 时自动取消前序 context 并递增代次，
// 配合 UI 线程回调内 Finish(seq) 守卫彻底杜绝迟到异步结果回滚覆盖新状态。
type LatestRunner struct {
	mu     sync.Mutex
	seq    uint64
	cancel context.CancelFunc
	active bool
}

// Begin 启动新一轮任务：自动取消上一轮未完成 context 并返回新 context 与代次号。
func (r *LatestRunner) Begin(parent context.Context) (context.Context, uint64) {
	if parent == nil {
		parent = context.Background()
	}
	r.mu.Lock()
	prev := r.cancel
	r.seq++
	seq := r.seq
	ctx, cancel := context.WithCancel(parent)
	r.cancel = cancel
	r.active = true
	r.mu.Unlock()

	if prev != nil {
		prev()
	}
	return ctx, seq
}

// Cancel 取消当前在途任务并递增代次，确保已入队 UI 回调的旧结果也会被丢弃。
func (r *LatestRunner) Cancel() {
	r.mu.Lock()
	prev := r.cancel
	r.cancel = nil
	r.active = false
	r.seq++
	r.mu.Unlock()

	if prev != nil {
		prev()
	}
}

// Invalidate 与 Cancel 等价，适用于本地同步变更主动使旧后台刷新失效的场景。
func (r *LatestRunner) Invalidate() {
	r.Cancel()
}

// IsCurrent 判断给定代次号是否仍为当前有效代次。
func (r *LatestRunner) IsCurrent(seq uint64) bool {
	if seq == 0 {
		return false
	}
	r.mu.Lock()
	ok := r.seq == seq
	r.mu.Unlock()
	return ok
}

// Finish 在应用结果前核验代次并回收 context 资源；返回 false 表示该结果已过期应丢弃。
func (r *LatestRunner) Finish(seq uint64) bool {
	if seq == 0 {
		return false
	}
	r.mu.Lock()
	if r.seq != seq || !r.active {
		r.mu.Unlock()
		return false
	}
	cancel := r.cancel
	r.cancel = nil
	r.active = false
	r.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	return true
}

// Running 返回当前是否仍有最新一代任务处于运行态。
func (r *LatestRunner) Running() bool {
	r.mu.Lock()
	active := r.active
	r.mu.Unlock()
	return active
}

// RunLatest 启动受 LatestRunner 托管的后台任务，并在 dispatch（通常为 a.updateUI）内安全回写。
// 仅当任务未被新任务或 Cancel 取代时才会回写 onApply；父 context 自身超时仍会回写以便 UI 展示错误。
func RunLatest[R any](
	r *LatestRunner,
	parent context.Context,
	dispatch func(func()),
	work func(context.Context) R,
	onApply func(R),
) uint64 {
	if r == nil || work == nil {
		return 0
	}
	ctx, seq := r.Begin(parent)
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				r.Finish(seq)
				reportPanic("uistore.run_latest", rec)
			}
		}()
		res := work(ctx)
		if !r.IsCurrent(seq) {
			return
		}
		apply := func() {
			if !r.Finish(seq) {
				return
			}
			if onApply != nil {
				onApply(res)
			}
		}
		if dispatch != nil {
			dispatch(apply)
			return
		}
		apply()
	}()
	return seq
}

type keyedSlot struct {
	seq    uint64
	cancel context.CancelFunc
}

// KeyedLatestRunner 按实体键（如 agentKey、hostID、盘符）隔离管理多路并发最新任务，
// 任务完成或取消后自动清理空闲槽位，避免长期运行导致 map 膨胀。
type KeyedLatestRunner[K comparable] struct {
	mu      sync.Mutex
	nextSeq uint64
	slots   map[K]*keyedSlot
}

// Begin 为指定键启动新一轮任务，自动取消同一键的旧在途任务。
func (r *KeyedLatestRunner[K]) Begin(key K, parent context.Context) (context.Context, uint64) {
	if parent == nil {
		parent = context.Background()
	}
	r.mu.Lock()
	if r.slots == nil {
		r.slots = map[K]*keyedSlot{}
	}
	var prev context.CancelFunc
	if old := r.slots[key]; old != nil {
		prev = old.cancel
	}
	r.nextSeq++
	seq := r.nextSeq
	ctx, cancel := context.WithCancel(parent)
	r.slots[key] = &keyedSlot{seq: seq, cancel: cancel}
	r.mu.Unlock()

	if prev != nil {
		prev()
	}
	return ctx, seq
}

// Cancel 取消指定键的在途任务并使已入队旧回调失效。
func (r *KeyedLatestRunner[K]) Cancel(key K) {
	r.mu.Lock()
	var prev context.CancelFunc
	if old := r.slots[key]; old != nil {
		prev = old.cancel
		delete(r.slots, key)
	}
	r.mu.Unlock()

	if prev != nil {
		prev()
	}
}

// Invalidate 使指定键的在途或待回写刷新失效，语义等价于 Cancel(key)。
func (r *KeyedLatestRunner[K]) Invalidate(key K) {
	r.Cancel(key)
}

// CancelAll 取消全部键的在途任务，适用于模块切换清理或应用退出。
func (r *KeyedLatestRunner[K]) CancelAll() {
	r.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(r.slots))
	for k, slot := range r.slots {
		if slot != nil && slot.cancel != nil {
			cancels = append(cancels, slot.cancel)
		}
		delete(r.slots, k)
	}
	r.mu.Unlock()

	for _, cancel := range cancels {
		cancel()
	}
}

// IsCurrent 判断指定键的代次号是否仍为该键当前活跃任务。
func (r *KeyedLatestRunner[K]) IsCurrent(key K, seq uint64) bool {
	if seq == 0 {
		return false
	}
	r.mu.Lock()
	slot := r.slots[key]
	ok := slot != nil && slot.seq == seq
	r.mu.Unlock()
	return ok
}

// Finish 核验指定键代次并释放槽位与 context；返回 false 表示已过期。
func (r *KeyedLatestRunner[K]) Finish(key K, seq uint64) bool {
	if seq == 0 {
		return false
	}
	r.mu.Lock()
	slot := r.slots[key]
	if slot == nil || slot.seq != seq {
		r.mu.Unlock()
		return false
	}
	cancel := slot.cancel
	delete(r.slots, key)
	r.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	return true
}

// Running 判断指定键当前是否存在活跃任务。
func (r *KeyedLatestRunner[K]) Running(key K) bool {
	r.mu.Lock()
	_, ok := r.slots[key]
	r.mu.Unlock()
	return ok
}

// RunningCount 返回当前存在活跃任务的键数量。
func (r *KeyedLatestRunner[K]) RunningCount() int {
	r.mu.Lock()
	n := len(r.slots)
	r.mu.Unlock()
	return n
}

// RunKeyedLatest 为指定键启动受托管异步任务并在 dispatch 中安全回写。
func RunKeyedLatest[K comparable, R any](
	r *KeyedLatestRunner[K],
	key K,
	parent context.Context,
	dispatch func(func()),
	work func(context.Context) R,
	onApply func(R),
) uint64 {
	if r == nil || work == nil {
		return 0
	}
	ctx, seq := r.Begin(key, parent)
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				r.Finish(key, seq)
				reportPanic("uistore.run_keyed_latest", rec)
			}
		}()
		res := work(ctx)
		if !r.IsCurrent(key, seq) {
			return
		}
		apply := func() {
			if !r.Finish(key, seq) {
				return
			}
			if onApply != nil {
				onApply(res)
			}
		}
		if dispatch != nil {
			dispatch(apply)
			return
		}
		apply()
	}()
	return seq
}
