package host

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/fuzzy"
	"agent_deck/internal/kit/uistore"
)

type registrySnapshot struct {
	version        uint64
	all            []Feature
	byID           map[ModuleID]Feature
	byGroup        map[ModuleGroup][]Feature
	visibleByGroup map[ModuleGroup][]Feature
	tickers        []BackgroundTicker
}

// FeatureRegistry 统一管理已装配的垂直业务积木，并按开闭原则自动分发可选能力接口生命周期。
type FeatureRegistry struct {
	mu      sync.Mutex
	order   []ModuleID
	byID    map[ModuleID]Feature
	version uint64
	snap    atomic.Pointer[registrySnapshot]
}

// NewFeatureRegistry 创建空的微内核业务积木注册表
func NewFeatureRegistry() *FeatureRegistry {
	r := &FeatureRegistry{
		byID: make(map[ModuleID]Feature),
	}
	r.rebuildSnapshotLocked()
	return r
}

func (r *FeatureRegistry) snapshot() *registrySnapshot {
	if r == nil {
		return nil
	}
	return r.snap.Load()
}

func (r *FeatureRegistry) rebuildSnapshotLocked() {
	r.version++
	all := make([]Feature, 0, len(r.order))
	byID := make(map[ModuleID]Feature, len(r.byID))
	byGroup := make(map[ModuleGroup][]Feature, 4)
	visibleByGroup := make(map[ModuleGroup][]Feature, 4)
	var tickers []BackgroundTicker
	for _, id := range r.order {
		f, ok := r.byID[id]
		if !ok {
			continue
		}
		all = append(all, f)
		byID[id] = f
		meta := f.Meta()
		byGroup[meta.Group] = append(byGroup[meta.Group], f)
		if !meta.Hidden {
			visibleByGroup[meta.Group] = append(visibleByGroup[meta.Group], f)
		}
		if bt, ok := f.(BackgroundTicker); ok {
			tickers = append(tickers, bt)
		}
	}
	all = all[:len(all):len(all)]
	for g, list := range byGroup {
		byGroup[g] = list[:len(list):len(list)]
	}
	for g, list := range visibleByGroup {
		visibleByGroup[g] = list[:len(list):len(list)]
	}
	tickers = tickers[:len(tickers):len(tickers)]
	r.snap.Store(&registrySnapshot{
		version:        r.version,
		all:            all,
		byID:           byID,
		byGroup:        byGroup,
		visibleByGroup: visibleByGroup,
		tickers:        tickers,
	})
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
	r.rebuildSnapshotLocked()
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
	r.rebuildSnapshotLocked()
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
	r.rebuildSnapshotLocked()
	return true
}

// Version returns the monotonic snapshot version incremented on every registration mutation.
func (r *FeatureRegistry) Version() uint64 {
	if s := r.snapshot(); s != nil {
		return s.version
	}
	return 0
}

// Get 按 ModuleID 无锁查找已注册的业务积木
func (r *FeatureRegistry) Get(id ModuleID) (Feature, bool) {
	if id == "" {
		return nil, false
	}
	if s := r.snapshot(); s != nil {
		f, ok := s.byID[id]
		return f, ok
	}
	return nil, false
}

// Len 返回当前已注册的业务积木总数
func (r *FeatureRegistry) Len() int {
	if s := r.snapshot(); s != nil {
		return len(s.all)
	}
	return 0
}

// All 按注册顺序返回全部已注册业务积木的不可变快照切片（零锁零分配）
func (r *FeatureRegistry) All() []Feature {
	if s := r.snapshot(); s != nil {
		return s.all
	}
	return nil
}

// ByGroup 按注册顺序返回属于指定导航分组的全部业务积木不可变快照切片（包含 Hidden 项，零锁零分配）
func (r *FeatureRegistry) ByGroup(group ModuleGroup) []Feature {
	if s := r.snapshot(); s != nil {
		return s.byGroup[group]
	}
	return nil
}

// VisibleByGroup 按注册顺序返回指定导航分组中非隐藏业务积木的不可变快照切片（零锁零分配）
func (r *FeatureRegistry) VisibleByGroup(group ModuleGroup) []Feature {
	if s := r.snapshot(); s != nil {
		return s.visibleByGroup[group]
	}
	return nil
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
func (r *FeatureRegistry) RegisterAllOverlays(stack *uistore.OverlayStack[uikit.Palette]) {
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
	s := r.snapshot()
	if s == nil {
		return
	}
	for _, bt := range s.tickers {
		bt.OnTick(now, tickCount)
	}
}

// NeedsUITick checks whether any registered BackgroundTicker needs a UI-thread OnTick at (now, tick).
// Features that do not implement TickNeedChecker fall back to fallbackUnchecked.
func (r *FeatureRegistry) NeedsUITick(now time.Time, tick uint64, fallbackUnchecked bool) bool {
	s := r.snapshot()
	if s == nil {
		return false
	}
	for _, bt := range s.tickers {
		if tc, ok := bt.(TickNeedChecker); ok {
			if tc.NeedsUITick(now, tick) {
				return true
			}
		} else if fallbackUnchecked {
			return true
		}
	}
	return false
}

// DispatchTickIfNeeded invokes OnTick only on tickers reporting NeedsUITick(now, tick)==true
// (and on tickers without TickNeedChecker when includeUnchecked is true).
func (r *FeatureRegistry) DispatchTickIfNeeded(now time.Time, tickCount int, includeUnchecked bool) {
	s := r.snapshot()
	if s == nil {
		return
	}
	tick := uint64(max(0, tickCount))
	for _, bt := range s.tickers {
		if tc, ok := bt.(TickNeedChecker); ok {
			if tc.NeedsUITick(now, tick) {
				bt.OnTick(now, tickCount)
			}
		} else if includeUnchecked {
			bt.OnTick(now, tickCount)
		}
	}
}

func (r *FeatureRegistry) RunningTerminalCount() int {
	total := 0
	for _, f := range r.All() {
		if p, ok := f.(TerminalQuitProvider); ok {
			total += p.RunningTerminalCount()
		}
	}
	return total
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

// FilterAndRankCommands 按分类与 fzf V2 模糊匹配（支持 Title 与 LanguageNeutralName 双语检索）过滤并排序全局命令面板条目
func FilterAndRankCommands(items []CommandAction, category, query string, limit int) []CommandAction {
	q := strings.TrimSpace(query)
	type scoredAction struct {
		item  CommandAction
		score int
	}
	scoreItem := func(it CommandAction) (int, bool) {
		if q == "" {
			return it.Priority, true
		}
		best := -1
		matched := false
		if r, ok := fuzzy.Match(q, it.Title); ok {
			s := r.Score + 200
			if !matched || s > best {
				best = s
				matched = true
			}
		}
		if it.LanguageNeutralName != "" {
			if r, ok := fuzzy.Match(q, it.LanguageNeutralName); ok {
				s := r.Score + 180
				if !matched || s > best {
					best = s
					matched = true
				}
			}
		}
		hay := it.Title + " " + it.LanguageNeutralName + " " + it.Subtitle + " " + it.Keywords
		if r, ok := fuzzy.Match(q, hay); ok {
			if !matched || r.Score > best {
				best = r.Score
				matched = true
			}
		}
		if !matched {
			return 0, false
		}
		return best + it.Priority, true
	}

	scored := make([]scoredAction, 0, len(items))
	for _, it := range items {
		if category != "" && category != "all" && !strings.EqualFold(it.Category, category) {
			continue
		}
		if sc, ok := scoreItem(it); ok {
			scored = append(scored, scoredAction{item: it, score: sc})
		}
	}
	sort.SliceStable(scored, func(i, j int) bool { return scored[i].score > scored[j].score })
	if limit > 0 && len(scored) > limit {
		scored = scored[:limit]
	}
	out := make([]CommandAction, len(scored))
	for i, s := range scored {
		out[i] = s.item
	}
	return out
}

// CommandPaletteCache memoizes collected CommandAction items and filtered/ranked hits across frames
// so hover and keyboard navigation avoid re-collecting all modules and re-running fuzzy matching.
type CommandPaletteCache struct {
	locale         string
	workspaceMode  bool
	registryVer    uint64
	itemsValid     bool
	items          []CommandAction
	filterCategory string
	filterQuery    string
	filterLimit    int
	hitsValid      bool
	hits           []CommandAction
}

// Invalidate resets cached collected commands and filtered hits (e.g., on palette open/close).
func (c *CommandPaletteCache) Invalidate() {
	c.itemsValid = false
	c.hitsValid = false
	c.items = nil
	c.hits = nil
}

// Resolve returns memoized filtered commands, calling collect only when palette session state,
// locale, workspace mode, or registry version changed, and re-ranking only when query/category changed.
func (c *CommandPaletteCache) Resolve(
	locale string,
	workspaceMode bool,
	registryVer uint64,
	category, query string,
	limit int,
	collect func() []CommandAction,
) []CommandAction {
	if !c.itemsValid || c.locale != locale || c.workspaceMode != workspaceMode || c.registryVer != registryVer {
		c.items = collect()
		c.locale = locale
		c.workspaceMode = workspaceMode
		c.registryVer = registryVer
		c.itemsValid = true
		c.hitsValid = false
	}
	if !c.hitsValid || c.filterCategory != category || c.filterQuery != query || c.filterLimit != limit {
		c.hits = FilterAndRankCommands(c.items, category, query, limit)
		c.filterCategory = category
		c.filterQuery = query
		c.filterLimit = limit
		c.hitsValid = true
	}
	return c.hits
}

// DispatchShortcut 按顺序将快捷键交给实现 ShortcutProvider 的积木，命中首个即停止
func (r *FeatureRegistry) DispatchShortcut() bool {
	for _, f := range r.All() {
		if sp, ok := f.(ShortcutProvider); ok && sp.HandleShortcut() {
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
