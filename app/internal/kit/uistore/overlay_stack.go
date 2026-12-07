package uistore

import "sort"

// OverlayKind 划分浮层的基础层级与快捷键阻塞语义。
type OverlayKind uint8

const (
	OverlayPassive  OverlayKind = iota // 非阻塞提示层（如 Toast）
	OverlayDrawer                      // 侧边抽屉（支持 Esc 关闭，默认不视为阻塞模态框）
	OverlayModal                       // 普通模态弹窗（阻塞底层全局快捷键）
	OverlayCritical                    // 高优先级阻塞确认层（如退出保存、文件占用解锁）
)

// OverlaySpec 声明一个受统一浮层栈托管的抽屉或模态弹窗。
// 一处注册即可同时驱动 z-order 渲染、阻塞态判定与 Esc 逆序关闭，避免多处清单遗漏漂移。
type OverlaySpec[P any] struct {
	ID                   string
	Kind                 OverlayKind
	Order                int
	SkipRenderWhenClosed bool
	IsOpen               func() bool
	OnEscape             func() bool
	Render               func(pal P)
}

type registeredOverlay[P any] struct {
	spec  OverlaySpec[P]
	regNo uint64
}

// OverlayStack 统一维护浮层注册表、渲染顺序、模态阻塞状态与 Esc 关闭链。
type OverlayStack[P any] struct {
	nextReg uint64
	layers  []registeredOverlay[P]
}

// Register 注册或按 ID 替换一个浮层，并按 (Kind, Order, 注册顺序) 稳定排序。
func (s *OverlayStack[P]) Register(spec OverlaySpec[P]) {
	if s == nil || spec.ID == "" {
		return
	}
	for i := range s.layers {
		if s.layers[i].spec.ID == spec.ID {
			s.layers[i].spec = spec
			s.sortLayers()
			return
		}
	}
	s.nextReg++
	s.layers = append(s.layers, registeredOverlay[P]{
		spec:  spec,
		regNo: s.nextReg,
	})
	s.sortLayers()
}

// Unregister 按 ID 注销浮层。
func (s *OverlayStack[P]) Unregister(id string) bool {
	if s == nil || id == "" {
		return false
	}
	for i := range s.layers {
		if s.layers[i].spec.ID == id {
			copy(s.layers[i:], s.layers[i+1:])
			var zero registeredOverlay[P]
			s.layers[len(s.layers)-1] = zero
			s.layers = s.layers[:len(s.layers)-1]
			return true
		}
	}
	return false
}

// HasBlockingModal 判断当前是否存在任一打开的阻塞模态层（OverlayModal 及以上）。
func (s *OverlayStack[P]) HasBlockingModal() bool {
	if s == nil {
		return false
	}
	for i := len(s.layers) - 1; i >= 0; i-- {
		sp := s.layers[i].spec
		if sp.Kind < OverlayModal {
			break
		}
		if sp.IsOpen != nil && sp.IsOpen() {
			return true
		}
	}
	return false
}

// HasOpenDrawer 判断当前是否存在打开的抽屉层。
func (s *OverlayStack[P]) HasOpenDrawer() bool {
	if s == nil {
		return false
	}
	for i := range s.layers {
		sp := s.layers[i].spec
		if sp.Kind == OverlayDrawer && sp.IsOpen != nil && sp.IsOpen() {
			return true
		}
	}
	return false
}

// TopOpenID 返回当前最顶层打开的浮层 ID（不含 OverlayPassive），无则返回空串。
func (s *OverlayStack[P]) TopOpenID() string {
	if s == nil {
		return ""
	}
	for i := len(s.layers) - 1; i >= 0; i-- {
		sp := s.layers[i].spec
		if sp.Kind == OverlayPassive {
			continue
		}
		if sp.IsOpen != nil && sp.IsOpen() {
			return sp.ID
		}
	}
	return ""
}

// HandleEscape 按 z-order 逆序将 Escape 事件交给最顶层打开的浮层处理。
// 若最顶层为阻塞模态框但未提供 OnEscape（或拒绝关闭），也会拦截事件避免穿透到底层。
func (s *OverlayStack[P]) HandleEscape() bool {
	if s == nil {
		return false
	}
	for i := len(s.layers) - 1; i >= 0; i-- {
		sp := s.layers[i].spec
		if sp.Kind == OverlayPassive || sp.IsOpen == nil || !sp.IsOpen() {
			continue
		}
		if sp.OnEscape != nil && sp.OnEscape() {
			return true
		}
		if sp.Kind >= OverlayModal {
			return true
		}
	}
	return false
}

// RenderAll 按 z-order 从底到顶依次渲染全部浮层。
// 默认即使关闭态也调用 Render 以保留 MyGo Transition 离场动画；若指定 SkipRenderWhenClosed 则跳过。
func (s *OverlayStack[P]) RenderAll(pal P) {
	if s == nil {
		return
	}
	for i := range s.layers {
		sp := s.layers[i].spec
		if sp.Render == nil {
			continue
		}
		if sp.SkipRenderWhenClosed && (sp.IsOpen == nil || !sp.IsOpen()) {
			continue
		}
		sp.Render(pal)
	}
}

// Each 按 z-order 从底到顶遍历已注册浮层规范。
func (s *OverlayStack[P]) Each(fn func(OverlaySpec[P])) {
	if s == nil || fn == nil {
		return
	}
	for i := range s.layers {
		fn(s.layers[i].spec)
	}
}

// Len 返回已注册浮层数量。
func (s *OverlayStack[P]) Len() int {
	if s == nil {
		return 0
	}
	return len(s.layers)
}

func (s *OverlayStack[P]) sortLayers() {
	sort.SliceStable(s.layers, func(i, j int) bool {
		a, b := s.layers[i], s.layers[j]
		if a.spec.Kind != b.spec.Kind {
			return a.spec.Kind < b.spec.Kind
		}
		if a.spec.Order != b.spec.Order {
			return a.spec.Order < b.spec.Order
		}
		return a.regNo < b.regNo
	})
}
