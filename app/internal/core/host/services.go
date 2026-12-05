package host

import (
	"reflect"
	"sync"
)

// ServiceStore 是宿主维护的类型安全服务容器，使同层模块可通过 L1/L2 定义的窄接口协作而无需互相 import。
type ServiceStore struct {
	mu       sync.RWMutex
	services map[reflect.Type]any
}

// NewServiceStore 创建空服务容器。
func NewServiceStore() *ServiceStore {
	return &ServiceStore{
		services: map[reflect.Type]any{},
	}
}

// Register 在服务容器中注册指定接口/类型 T 的实现。
func RegisterService[T any](store *ServiceStore, svc T) {
	if store == nil {
		return
	}
	t := reflect.TypeFor[T]()
	store.mu.Lock()
	if store.services == nil {
		store.services = map[reflect.Type]any{}
	}
	store.services[t] = svc
	store.mu.Unlock()
}

// LookupService 从服务容器中按类型安全查找接口/类型 T 的实现。
func LookupService[T any](store *ServiceStore) (T, bool) {
	var zero T
	if store == nil {
		return zero, false
	}
	t := reflect.TypeFor[T]()
	store.mu.RLock()
	raw, ok := store.services[t]
	store.mu.RUnlock()
	if !ok || raw == nil {
		return zero, false
	}
	val, castOK := raw.(T)
	if !castOK {
		return zero, false
	}
	return val, true
}

// UseService 从 HostContext 查找类型安全的跨域窄服务端口。
func UseService[T any](h HostContext) (T, bool) {
	var zero T
	if h == nil {
		return zero, false
	}
	return LookupService[T](h.Services())
}

// ProvideService 向 HostContext 注册类型安全的跨域窄服务端口。
func ProvideService[T any](h HostContext, svc T) {
	if h == nil {
		return
	}
	RegisterService[T](h.Services(), svc)
}
