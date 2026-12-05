package uistore

import (
	"reflect"
	"sync"
	"sync/atomic"
)

type busSubscription struct {
	id     uint64
	active atomic.Bool
	fn     any
}

// EventBus 提供类型安全的同步领域事件总线（对标 Pinia 跨 Store 协作）。
// 推荐在 UI 主线程（或 updateUI 回调内）发布，保证确定性顺序与零竞态；
// 同时支持发布期间重入发布以及动态取消订阅，不会死锁或越界。
type EventBus struct {
	mu       sync.Mutex
	nextID   uint64
	handlers map[reflect.Type][]*busSubscription
}

// NewEventBus 创建初始化后的领域事件总线。
func NewEventBus() *EventBus {
	return &EventBus{
		handlers: map[reflect.Type][]*busSubscription{},
	}
}

// Subscribe 注册指定事件类型的订阅回调，返回可幂等调用的取消函数。
func Subscribe[T any](bus *EventBus, handler func(T)) func() {
	if bus == nil || handler == nil {
		return func() {}
	}
	eventType := reflect.TypeFor[T]()
	sub := &busSubscription{fn: handler}
	sub.active.Store(true)

	bus.mu.Lock()
	if bus.handlers == nil {
		bus.handlers = map[reflect.Type][]*busSubscription{}
	}
	bus.nextID++
	sub.id = bus.nextID
	bus.handlers[eventType] = append(bus.handlers[eventType], sub)
	bus.mu.Unlock()

	return func() {
		if !sub.active.Swap(false) {
			return
		}
		bus.mu.Lock()
		list := bus.handlers[eventType]
		for i, item := range list {
			if item.id == sub.id {
				copy(list[i:], list[i+1:])
				list[len(list)-1] = nil
				list = list[:len(list)-1]
				break
			}
		}
		if len(list) == 0 {
			delete(bus.handlers, eventType)
		} else {
			bus.handlers[eventType] = list
		}
		bus.mu.Unlock()
	}
}

// Publish 同步向指定事件类型的全部活跃订阅者按注册顺序派发事件。
// 单事件类型订阅者不超过 8 个时走栈缓冲快照，派发热路径零堆分配。
func Publish[T any](bus *EventBus, event T) {
	if bus == nil {
		return
	}
	eventType := reflect.TypeFor[T]()

	bus.mu.Lock()
	list := bus.handlers[eventType]
	n := len(list)
	if n == 0 {
		bus.mu.Unlock()
		return
	}
	var stackBuf [8]*busSubscription
	var snap []*busSubscription
	if n <= len(stackBuf) {
		snap = stackBuf[:n]
	} else {
		snap = make([]*busSubscription, n)
	}
	copy(snap, list)
	bus.mu.Unlock()

	for _, sub := range snap {
		if !sub.active.Load() {
			continue
		}
		sub.fn.(func(T))(event)
	}
}

// HasSubscribers 判断指定事件类型当前是否存在至少一个活跃订阅者。
func HasSubscribers[T any](bus *EventBus) bool {
	if bus == nil {
		return false
	}
	eventType := reflect.TypeFor[T]()
	bus.mu.Lock()
	defer bus.mu.Unlock()
	return len(bus.handlers[eventType]) > 0
}

// SubscriberCount 返回总线当前所有事件类型的总订阅数。
func (b *EventBus) SubscriberCount() int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	total := 0
	for _, list := range b.handlers {
		total += len(list)
	}
	return total
}

// Clear 停用并清空全部订阅者，用于应用退出清理闭包引用。
func (b *EventBus) Clear() {
	if b == nil {
		return
	}
	b.mu.Lock()
	for _, list := range b.handlers {
		for _, sub := range list {
			sub.active.Store(false)
		}
	}
	clear(b.handlers)
	b.mu.Unlock()
}
