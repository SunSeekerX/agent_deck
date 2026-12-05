package uistore

// Revision 标识领域 Store 的单调递增数据版本号，供视图层衍生缓存判定失效。
type Revision uint64

// Bump 在状态变更后递增并返回最新版本号。
func (r *Revision) Bump() uint64 {
	if r == nil {
		return 0
	}
	*r++
	return uint64(*r)
}

// Value 返回当前版本号。
func (r *Revision) Value() uint64 {
	if r == nil {
		return 0
	}
	return uint64(*r)
}

// Memo 按可比较键缓存视图衍生结果（对标 Pinia getters），命中时零堆分配 O(1) 返回。
// 典型用法是将多个 Store 的 Revision 与筛选参数组合成 struct 作为 K。
type Memo[K comparable, V any] struct {
	valid bool
	key   K
	val   V
}

// Get 若键命中直接返回缓存值，否则调用 compute 计算并更新缓存。
func (m *Memo[K, V]) Get(key K, compute func() V) V {
	if m.valid && m.key == key {
		return m.val
	}
	var next V
	if compute != nil {
		next = compute()
	}
	m.key = key
	m.val = next
	m.valid = true
	return next
}

// Peek 仅读取当前有效缓存而不触发重新计算。
func (m *Memo[K, V]) Peek() (V, bool) {
	if !m.valid {
		var zero V
		return zero, false
	}
	return m.val, true
}

// Invalidate 清空缓存并释放内部引用，便于 GC 及时回收切片或指针。
func (m *Memo[K, V]) Invalidate() {
	var zeroK K
	var zeroV V
	m.valid = false
	m.key = zeroK
	m.val = zeroV
}
