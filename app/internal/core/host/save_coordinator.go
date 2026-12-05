package host

import (
	"errors"
	"fmt"
	"sync"

	"agent_deck/internal/kit/uistore"
)

// SaveParticipant 抽象单个业务域的串行落盘参与者，统一由 SaveCoordinator 在退出/重试/取消时编排，
// 消除壳层手工跨越模块边界直接加锁检查私有保存状态。
type SaveParticipant interface {
	Flush() error
	Discard()
	Reopen()
}

// RetryableSaveParticipant 为支持重新提交最近失败快照的参与者提供可选扩展接口
type RetryableSaveParticipant interface {
	SaveParticipant
	RetryLatest() error
}

// SerialSaveParticipant 将泛型 uistore.SerialSaveQueue[T] 封装为标准 SaveParticipant。
// Discard 会关闭并排空当前队列；若退出被用户取消，Reopen 将借助 factory 重建可用队列以继续安全落盘。
type SerialSaveParticipant[T any] struct {
	mu      sync.RWMutex
	queue   *uistore.SerialSaveQueue[T]
	factory func() *uistore.SerialSaveQueue[T]
}

// NewSerialSaveParticipant 创建封装泛型串行落盘队列的保存参与者。
// factory 可选；若提供则会在 Reopen 时重建全新队列实例。
func NewSerialSaveParticipant[T any](queue *uistore.SerialSaveQueue[T], factory func() *uistore.SerialSaveQueue[T]) *SerialSaveParticipant[T] {
	if queue == nil && factory != nil {
		queue = factory()
	}
	return &SerialSaveParticipant[T]{
		queue:   queue,
		factory: factory,
	}
}

// Queue 返回当前活跃的底层串行落盘队列
func (p *SerialSaveParticipant[T]) Queue() *uistore.SerialSaveQueue[T] {
	if p == nil {
		return nil
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.queue
}

// Flush 立即提升防抖任务并等待底层队列全部排空
func (p *SerialSaveParticipant[T]) Flush() error {
	q := p.Queue()
	if q == nil {
		return nil
	}
	return q.Flush()
}

// RetryLatest 重新提交底层队列最近一次保存失败的最新快照并等待结果
func (p *SerialSaveParticipant[T]) RetryLatest() error {
	q := p.Queue()
	if q == nil {
		return nil
	}
	return q.RetryLatest()
}

// Discard 关闭底层队列并丢弃尚未执行的待落盘快照
func (p *SerialSaveParticipant[T]) Discard() {
	q := p.Queue()
	if q == nil {
		return
	}
	q.DiscardPending()
}

// Reopen 在用户放弃退出后重新打开可用落盘队列
func (p *SerialSaveParticipant[T]) Reopen() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.factory != nil {
		p.queue = p.factory()
	}
}

// FuncSaveParticipant 允许轻量级或自定义保存队列通过回调函数直接接入 SaveCoordinator
type FuncSaveParticipant struct {
	FlushFn   func() error
	RetryFn   func() error
	DiscardFn func()
	ReopenFn  func()
}

// Flush 执行刷新回调
func (f FuncSaveParticipant) Flush() error {
	if f.FlushFn == nil {
		return nil
	}
	return f.FlushFn()
}

// RetryLatest 执行重试回调（未提供 RetryFn 时自动回退到 Flush）
func (f FuncSaveParticipant) RetryLatest() error {
	if f.RetryFn != nil {
		return f.RetryFn()
	}
	return f.Flush()
}

// Discard 执行放弃待保存任务回调
func (f FuncSaveParticipant) Discard() {
	if f.DiscardFn != nil {
		f.DiscardFn()
	}
}

// Reopen 执行重开保存通道回调
func (f FuncSaveParticipant) Reopen() {
	if f.ReopenFn != nil {
		f.ReopenFn()
	}
}

// SaveCoordinator 统一协调全应用所有命名 SaveParticipant 的冲刷、重试、放弃与重开
type SaveCoordinator struct {
	mu           sync.RWMutex
	order        []string
	participants map[string]SaveParticipant
}

// NewSaveCoordinator 创建保存协调器
func NewSaveCoordinator() *SaveCoordinator {
	return &SaveCoordinator{
		participants: make(map[string]SaveParticipant),
	}
}

// Register 注册或按名称原地替换一个保存参与者
func (c *SaveCoordinator) Register(name string, p SaveParticipant) {
	if c == nil || name == "" || p == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.participants == nil {
		c.participants = make(map[string]SaveParticipant)
	}
	if _, exists := c.participants[name]; !exists {
		c.order = append(c.order, name)
	}
	c.participants[name] = p
}

// Unregister 按名称注销保存参与者
func (c *SaveCoordinator) Unregister(name string) bool {
	if c == nil || name == "" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.participants[name]; !ok {
		return false
	}
	delete(c.participants, name)
	for i, cur := range c.order {
		if cur == name {
			copy(c.order[i:], c.order[i+1:])
			c.order = c.order[:len(c.order)-1]
			break
		}
	}
	return true
}

// Get 按名称获取已注册的保存参与者
func (c *SaveCoordinator) Get(name string) (SaveParticipant, bool) {
	if c == nil || name == "" {
		return nil, false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	p, ok := c.participants[name]
	return p, ok
}

// Len 返回当前注册的保存参与者数量
func (c *SaveCoordinator) Len() int {
	if c == nil {
		return 0
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.order)
}

// Names 按注册顺序返回全部参与者名称
func (c *SaveCoordinator) Names() []string {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]string, len(c.order))
	copy(out, c.order)
	return out
}

type namedParticipant struct {
	name string
	p    SaveParticipant
}

func (c *SaveCoordinator) snapshot() []namedParticipant {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]namedParticipant, 0, len(c.order))
	for _, name := range c.order {
		if p, ok := c.participants[name]; ok {
			out = append(out, namedParticipant{name: name, p: p})
		}
	}
	return out
}

// Flush 仅冲刷指定名称的单个保存参与者
func (c *SaveCoordinator) Flush(name string) error {
	p, ok := c.Get(name)
	if !ok {
		return nil
	}
	if err := p.Flush(); err != nil {
		return fmt.Errorf("flush %s: %w", name, err)
	}
	return nil
}

// FlushAll 按注册顺序冲刷全部保存参与者并汇总错误
func (c *SaveCoordinator) FlushAll() error {
	var errs []error
	for _, item := range c.snapshot() {
		if err := item.p.Flush(); err != nil {
			errs = append(errs, fmt.Errorf("flush %s: %w", item.name, err))
		}
	}
	return errors.Join(errs...)
}

// RetryAll 按注册顺序对全部参与者执行失败快照重试（未实现 RetryLatest 的参与者回退到 Flush）
func (c *SaveCoordinator) RetryAll() error {
	var errs []error
	for _, item := range c.snapshot() {
		var err error
		if rp, ok := item.p.(RetryableSaveParticipant); ok {
			err = rp.RetryLatest()
		} else {
			err = item.p.Flush()
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("retry %s: %w", item.name, err))
		}
	}
	return errors.Join(errs...)
}

// DiscardAll 通知全部参与者关闭并丢弃未落盘快照
func (c *SaveCoordinator) DiscardAll() {
	for _, item := range c.snapshot() {
		item.p.Discard()
	}
}

// ReopenAll 通知全部参与者重新打开落盘通道（供用户取消退出后恢复正常自动保存）
func (c *SaveCoordinator) ReopenAll() {
	for _, item := range c.snapshot() {
		item.p.Reopen()
	}
}
