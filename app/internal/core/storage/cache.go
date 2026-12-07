package storage

import (
	"sync"
	"sync/atomic"

	"github.com/VictoriaMetrics/fastcache"
	"github.com/maypok86/otter/v2"
)

const (
	// fastCacheSmallLimitBytes 低于该阈值的字节切片走 FastCache 原生 Set/HasGet；
	// 超过该阈值（如 >60KiB ~ 多 MB 会话详情）自动切入 SetBig/GetBig 分片大对象通道，杜绝静默丢弃。
	fastCacheSmallLimitBytes = 60 * 1024
	fastCacheBigKeyPrefix    = "big:"
)

// CacheStats 描述热缓存层实时命中率与容量指标
type CacheStats struct {
	ObjectEntries int
	ObjectHits    int64
	ObjectMisses  int64
	ByteEntries   uint64
	ByteUsedBytes uint64
	ByteHits      int64
	ByteMisses    int64
}

// HitRatio 返回综合热缓存命中率（0..1）
func (s CacheStats) HitRatio() float64 {
	hits := s.ObjectHits + s.ByteHits
	total := hits + s.ObjectMisses + s.ByteMisses
	if total == 0 {
		return 0
	}
	return float64(hits) / float64(total)
}

// HotCache 封装进程内纳秒级双引擎热缓存：
// - Otter v2 (S3-FIFO 无锁并发对象缓存)：存放解析后的结构体（会话详情、搜索结果等）
// - FastCache (堆外分片零 GC 字节缓存)：同时支持小对象（Set/HasGet）与大体积多 MB 对象（SetBig/GetBig）
type HotCache struct {
	objCache  *otter.Cache[string, any]
	byteCache *fastcache.Cache

	groupMu   sync.Mutex
	groupKeys map[string]map[string]struct{}

	objHits    atomic.Int64
	objMisses  atomic.Int64
	byteHits   atomic.Int64
	byteMisses atomic.Int64
}

// NewHotCache 创建进程内双引擎热缓存；byteBudgetMB 为 FastCache 字节预算（传 <=0 时跳过堆外字节缓存，仅启用 Otter v2 对象缓存）
func NewHotCache(maxObjects int, byteBudgetMB int) (*HotCache, error) {
	if maxObjects <= 0 {
		maxObjects = 4096
	}
	oc, err := otter.New(&otter.Options[string, any]{
		MaximumSize: maxObjects,
	})
	if err != nil {
		return nil, err
	}
	var fc *fastcache.Cache
	if byteBudgetMB > 0 {
		if byteBudgetMB < 16 {
			byteBudgetMB = 32
		}
		if byteBudgetMB > 1024 {
			byteBudgetMB = 1024
		}
		fc = fastcache.New(byteBudgetMB * 1024 * 1024)
	}
	return &HotCache{
		objCache:  oc,
		byteCache: fc,
		groupKeys: make(map[string]map[string]struct{}),
	}, nil
}

// GetObject 从 Otter v2 无锁对象缓存读取条目
func (c *HotCache) GetObject(key string) (any, bool) {
	if c == nil || c.objCache == nil || key == "" {
		return nil, false
	}
	v, ok := c.objCache.GetIfPresent(key)
	if ok {
		c.objHits.Add(1)
	} else {
		c.objMisses.Add(1)
	}
	return v, ok
}

// SetObject 写入条目至 Otter v2 对象缓存
func (c *HotCache) SetObject(key string, val any) {
	if c == nil || c.objCache == nil || key == "" || val == nil {
		return
	}
	c.objCache.Set(key, val)
}

// DeleteObject 从 Otter v2 移除指定键
func (c *HotCache) DeleteObject(key string) {
	if c == nil || c.objCache == nil || key == "" {
		return
	}
	c.objCache.Invalidate(key)
}

// GetBytes 从 FastCache 堆外字节缓存读取副本（自动兼容 <=60KiB 小条目与 >60KiB SetBig 大条目）
func (c *HotCache) GetBytes(key string) ([]byte, bool) {
	if c == nil || c.byteCache == nil || key == "" {
		return nil, false
	}
	if val, ok := c.byteCache.HasGet(nil, []byte(key)); ok {
		c.byteHits.Add(1)
		return val, true
	}
	if bigVal := c.byteCache.GetBig(nil, []byte(fastCacheBigKeyPrefix+key)); len(bigVal) > 0 {
		c.byteHits.Add(1)
		return bigVal, true
	}
	c.byteMisses.Add(1)
	return nil, false
}

// SetBytes 写入字节切片至 FastCache 堆外分片缓存（超过 60KiB 自动切入 SetBig 分片通道避免被静默丢弃）
func (c *HotCache) SetBytes(key string, val []byte) {
	if c == nil || c.byteCache == nil || key == "" {
		return
	}
	bigKey := []byte(fastCacheBigKeyPrefix + key)
	smallKey := []byte(key)
	if len(val) > 0 && len(smallKey)+len(val) > fastCacheSmallLimitBytes {
		c.byteCache.Del(smallKey)
		c.byteCache.SetBig(bigKey, val)
		return
	}
	c.byteCache.Del(bigKey)
	c.byteCache.Set(smallKey, val)
}

// DeleteBytes 从 FastCache 移除指定键（同时清理小对象与大对象分片键）
func (c *HotCache) DeleteBytes(key string) {
	if c == nil || c.byteCache == nil || key == "" {
		return
	}
	c.byteCache.Del([]byte(key))
	c.byteCache.Del([]byte(fastCacheBigKeyPrefix + key))
}

// TrackGroupKey 将缓存键登记到逻辑分组（如单条会话键），便于删除或版本升级时 O(1) 彻底失效所有版本
func (c *HotCache) TrackGroupKey(group, key string) {
	if c == nil || group == "" || key == "" {
		return
	}
	c.groupMu.Lock()
	defer c.groupMu.Unlock()
	if c.groupKeys == nil {
		c.groupKeys = make(map[string]map[string]struct{})
	}
	set := c.groupKeys[group]
	if set == nil {
		set = make(map[string]struct{}, 2)
		c.groupKeys[group] = set
	}
	set[key] = struct{}{}
}

// InvalidateGroup 一次性从 Otter v2 和 FastCache 中清除指定逻辑分组下登记的所有缓存键
func (c *HotCache) InvalidateGroup(group string) {
	if c == nil || group == "" {
		return
	}
	c.groupMu.Lock()
	set := c.groupKeys[group]
	delete(c.groupKeys, group)
	c.groupMu.Unlock()

	for key := range set {
		c.DeleteObject(key)
		c.DeleteBytes(key)
	}
}

// Clear 清空全部内存热缓存
func (c *HotCache) Clear() {
	if c == nil {
		return
	}
	c.groupMu.Lock()
	c.groupKeys = make(map[string]map[string]struct{})
	c.groupMu.Unlock()
	if c.objCache != nil {
		c.objCache.InvalidateAll()
	}
	if c.byteCache != nil {
		c.byteCache.Reset()
	}
}

// Stats 返回实时命中率与容量快照
func (c *HotCache) Stats() CacheStats {
	if c == nil {
		return CacheStats{}
	}
	var fs fastcache.Stats
	if c.byteCache != nil {
		c.byteCache.UpdateStats(&fs)
	}
	entries := 0
	if c.objCache != nil {
		entries = c.objCache.EstimatedSize()
	}
	return CacheStats{
		ObjectEntries: entries,
		ObjectHits:    c.objHits.Load(),
		ObjectMisses:  c.objMisses.Load(),
		ByteEntries:   fs.EntriesCount,
		ByteUsedBytes: fs.BytesSize,
		ByteHits:      c.byteHits.Load(),
		ByteMisses:    c.byteMisses.Load(),
	}
}

// Close 释放堆外缓存资源
func (c *HotCache) Close() {
	if c == nil {
		return
	}
	c.Clear()
}
