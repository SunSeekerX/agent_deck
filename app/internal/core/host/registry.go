package host

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/uistore"
	"github.com/egoist/mygo/ui"
)

// FeatureRegistry 统一管理已装配的垂直业务积木，并按开闭原则自动分发可选能力接口生命周期。
type FeatureRegistry struct {
	mu    sync.RWMutex
	order []ModuleID
	byID  map[ModuleID]Feature
}

// NewFeatureRegistry 创建空的微内核业务积木注册表
func NewFeatureRegistry() *FeatureRegistry {
	return &FeatureRegistry{
		byID: make(map[ModuleID]Feature),
	}
}

// Register 注册一个业务积木；若同 ID 已存在则原地替换并保持导航顺序不变
func (r *FeatureRegistry) Register(f Feature) {
	if r == nil || f == nil {
		return
	}
	id := f.ID()
	if id == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byID == nil {
		r.byID = make(map[ModuleID]Feature)
	}
	if _, exists := r.byID[id]; !exists {
		r.order = append(r.order, id)
	}
	r.byID[id] = f
}

// Replace 按 ID 原地替换已有业务积木并返回 true；若尚不存在则追加注册并返回 false
func (r *FeatureRegistry) Replace(f Feature) bool {
	if r == nil || f == nil {
		return false
	}
	id := f.ID()
	if id == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byID == nil {
		r.byID = make(map[ModuleID]Feature)
	}
	_, existed := r.byID[id]
	if !existed {
		r.order = append(r.order, id)
	}
	r.byID[id] = f
	return existed
}

// Unregister 按 ID 移除已注册的业务积木
func (r *FeatureRegistry) Unregister(id ModuleID) bool {
	if r == nil || id == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.byID[id]; !ok {
		return false
	}
	delete(r.byID, id)
	for i, cur := range r.order {
		if cur == id {
			copy(r.order[i:], r.order[i+1:])
			r.order = r.order[:len(r.order)-1]
			break
		}
	}
	return true
}

// Get 按 ModuleID 查找已注册的业务积木
func (r *FeatureRegistry) Get(id ModuleID) (Feature, bool) {
	if r == nil || id == "" {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	f, ok := r.byID[id]
	return f, ok
}

// Len 返回当前已注册的业务积木总数
func (r *FeatureRegistry) Len() int {
	if r == nil {
		return 0
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.order)
}

// All 按注册顺序返回全部已注册业务积木的浅拷贝切片
func (r *FeatureRegistry) All() []Feature {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Feature, 0, len(r.order))
	for _, id := range r.order {
		if f, ok := r.byID[id]; ok {
			out = append(out, f)
		}
	}
	return out
}

// ByGroup 按注册顺序返回属于指定导航分组的全部业务积木（包含 Hidden 项）
func (r *FeatureRegistry) ByGroup(group ModuleGroup) []Feature {
	all := r.All()
	var out []Feature
	for _, f := range all {
		if f.Meta().Group == group {
			out = append(out, f)
		}
	}
	return out
}

// VisibleByGroup 按注册顺序返回指定导航分组中非隐藏的业务积木
func (r *FeatureRegistry) VisibleByGroup(group ModuleGroup) []Feature {
	all := r.All()
	var out []Feature
	for _, f := range all {
		meta := f.Meta()
		if meta.Group == group && !meta.Hidden {
			out = append(out, f)
		}
	}
	return out
}

// InitAll 按注册顺序初始化全部业务积木并汇总任意初始化错误
func (r *FeatureRegistry) InitAll(h HostContext) error {
	var errs []error
	for _, f := range r.All() {
		if err := f.Init(h); err != nil {
			errs = append(errs, fmt.Errorf("init feature %s: %w", f.ID(), err))
		}
	}
	return errors.Join(errs...)
}

// RegisterAllOverlays 自动发现实现 OverlayProvider 的积木并将浮层注册到宿主统一浮层栈
func (r *FeatureRegistry) RegisterAllOverlays(stack *uistore.OverlayStack[*ui.Context, uikit.Palette]) {
	if stack == nil {
		return
	}
	for _, f := range r.All() {
		if op, ok := f.(OverlayProvider); ok {
			op.RegisterOverlays(stack)
		}
	}
}

// DispatchTick 向所有实现 BackgroundTicker 的积木派发周期节拍
func (r *FeatureRegistry) DispatchTick(now time.Time, tickCount int) {
	for _, f := range r.All() {
		if bt, ok := f.(BackgroundTicker); ok {
			bt.OnTick(now, tickCount)
		}
	}
}

// CollectQuitBlockers 询问全部实现 LifecycleHook 的积木并收集需要阻断退出的未保存项
func (r *FeatureRegistry) CollectQuitBlockers(sessionEnding bool) []QuitBlocker {
	var blockers []QuitBlocker
	for _, f := range r.All() {
		lh, ok := f.(LifecycleHook)
		if !ok {
			continue
		}
		if b := lh.BeforeQuit(sessionEnding); b != nil {
			item := *b
			if item.ModuleID == "" {
				item.ModuleID = f.ID()
			}
			blockers = append(blockers, item)
		}
	}
	return blockers
}

// ShutdownAll 按注册逆序（LIFO）依次关停所有实现 LifecycleHook 的积木并汇总错误
func (r *FeatureRegistry) ShutdownAll(ctx context.Context) error {
	all := r.All()
	var errs []error
	for i := len(all) - 1; i >= 0; i-- {
		f := all[i]
		if lh, ok := f.(LifecycleHook); ok {
			if err := lh.Shutdown(ctx); err != nil {
				errs = append(errs, fmt.Errorf("shutdown feature %s: %w", f.ID(), err))
			}
		}
	}
	return errors.Join(errs...)
}

// CollectCommands 聚合全部实现 CommandProvider 的积木贡献的全局命令面板条目
func (r *FeatureRegistry) CollectCommands() []CommandAction {
	var cmds []CommandAction
	for _, f := range r.All() {
		if cp, ok := f.(CommandProvider); ok {
			cmds = append(cmds, cp.Commands()...)
		}
	}
	return cmds
}

// FilterAndRankCommands 按分类、前缀/包含/子序列模糊匹配过滤并排序全局命令面板条目
func FilterAndRankCommands(items []CommandAction, category, query string, limit int) []CommandAction {
	q := strings.ToLower(strings.TrimSpace(query))
	score := func(it CommandAction) int {
		if q == "" {
			return it.Priority
		}
		hay := strings.ToLower(it.Title + " " + it.Subtitle + " " + it.Keywords)
		if strings.HasPrefix(hay, q) {
			return it.Priority + 400
		}
		if strings.Contains(hay, q) {
			return it.Priority + 300
		}
		rem := []rune(q)
		for _, ch := range hay {
			if len(rem) > 0 && ch == rem[0] {
				rem = rem[1:]
			}
		}
		if len(rem) == 0 && len([]rune(q)) >= 2 {
			return it.Priority + 160
		}
		return -1
	}
	var out []CommandAction
	for _, it := range items {
		if (category == "" || category == "all" || strings.EqualFold(it.Category, category)) && score(it) >= 0 {
			out = append(out, it)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return score(out[i]) > score(out[j]) })
	if limit > 0 && len(out) > limit {
		return out[:limit]
	}
	return out
}

// DispatchShortcut 按顺序将快捷键交给实现 ShortcutProvider 的积木，命中首个即停止
func (r *FeatureRegistry) DispatchShortcut(c *ui.Context) bool {
	for _, f := range r.All() {
		if sp, ok := f.(ShortcutProvider); ok && sp.HandleShortcut(c) {
			return true
		}
	}
	return false
}

// DispatchNavigate 协调模块切换时的 OnLeave -> OnEnter -> OnNavigate 生命周期调用
func (r *FeatureRegistry) DispatchNavigate(prevID, nextID ModuleID, payload any) {
	if prevID != "" && prevID != nextID {
		if prev, ok := r.Get(prevID); ok {
			if lh, ok := prev.(LifecycleHook); ok {
				lh.OnLeave()
			}
		}
	}
	if next, ok := r.Get(nextID); ok {
		if prevID != nextID {
			if lh, ok := next.(LifecycleHook); ok {
				lh.OnEnter()
			}
		}
		if rr, ok := next.(RouteReceiver); ok && payload != nil {
			rr.OnNavigate(payload)
		}
	}
}

// LoadAllDemoData 向所有实现 DemoLoader 的积木加载演示数据
func (r *FeatureRegistry) LoadAllDemoData() {
	for _, f := range r.All() {
		if dl, ok := f.(DemoLoader); ok {
			dl.LoadDemoData()
		}
	}
}

// RefreshAllDemoLocalizedData 在语言热切换后通知所有实现 DemoLoader 的积木刷新本地化文案
func (r *FeatureRegistry) RefreshAllDemoLocalizedData() {
	for _, f := range r.All() {
		if dl, ok := f.(DemoLoader); ok {
			dl.RefreshDemoLocalizedData()
		}
	}
}

// HasUnsavedDrafts 检查是否存在任一实现 ExternalNavProvider 的积木持有未保存草稿
func (r *FeatureRegistry) HasUnsavedDrafts() bool {
	for _, f := range r.All() {
		if enp, ok := f.(ExternalNavProvider); ok && enp.HasUnsavedDrafts() {
			return true
		}
	}
	return false
}

// BeforeStorageRestoreAll invokes BeforeStorageRestore on all StorageLifecycleHook features in LIFO order.
func (r *FeatureRegistry) BeforeStorageRestoreAll(ctx context.Context) error {
	all := r.All()
	var errs []error
	for i := len(all) - 1; i >= 0; i-- {
		f := all[i]
		if sh, ok := f.(StorageLifecycleHook); ok {
			if err := sh.BeforeStorageRestore(ctx); err != nil {
				errs = append(errs, fmt.Errorf("before storage restore %s: %w", f.ID(), err))
			}
		}
	}
	return errors.Join(errs...)
}

// AfterStorageRestoreAll invokes AfterStorageRestore on all StorageLifecycleHook features in registration order.
func (r *FeatureRegistry) AfterStorageRestoreAll(hub *storage.Hub) {
	for _, f := range r.All() {
		if sh, ok := f.(StorageLifecycleHook); ok {
			sh.AfterStorageRestore(hub)
		}
	}
}
