package storage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"agent_deck/internal/kit/applog"
	"github.com/cockroachdb/pebble/v2"
	"github.com/klauspost/compress/zstd"
)

// KVStore 封装基于 CockroachDB Pebble v2 的高吞吐持久化 LSM-Tree 引擎（内建 zstd 压缩）
type KVStore struct {
	dir    string
	db     *pebble.DB
	enc    *zstd.Encoder
	dec    *zstd.Decoder
	mu     sync.RWMutex
	closed bool
}

type pebbleAppLogger struct{}

func (pebbleAppLogger) Infof(format string, args ...any) {
	applog.L("storage.pebble").Debug(fmt.Sprintf(format, args...))
}

func (pebbleAppLogger) Errorf(format string, args ...any) {
	applog.L("storage.pebble").Error(fmt.Sprintf(format, args...))
}

func (pebbleAppLogger) Fatalf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	applog.RecordFatalError("storage.pebble", "pebble_fatal", errors.New(msg), nil)
	panic("pebble fatal: " + msg)
}

// OpenKV 打开或初始化 Pebble v2 LSM 存储目录
func OpenKV(dir string) (*KVStore, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, fmt.Errorf("Pebble KV directory cannot be empty")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("failed to create Pebble directory: %w", err)
	}
	opts := &pebble.Options{
		Logger: pebbleAppLogger{},
	}
	db, err := pebble.Open(dir, opts)
	if err != nil {
		return nil, fmt.Errorf("failed to open Pebble v2: %w", err)
	}
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedDefault))
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("failed to initialize zstd encoder: %w", err)
	}
	dec, err := zstd.NewReader(nil)
	if err != nil {
		_ = enc.Close()
		_ = db.Close()
		return nil, fmt.Errorf("failed to initialize zstd decoder: %w", err)
	}
	return &KVStore{
		dir: dir,
		db:  db,
		enc: enc,
		dec: dec,
	}, nil
}

func makeKVKey(ns, key string) []byte {
	return []byte(ns + "\x00" + key)
}

// Put 写入原始键值（非强制每次 fsync，兼顾高吞吐与 WAL 持久性）
func (k *KVStore) Put(ns, key string, val []byte) error {
	if k == nil {
		return nil
	}
	k.mu.RLock()
	defer k.mu.RUnlock()
	if k.closed || k.db == nil {
		return fmt.Errorf("Pebble KV is closed")
	}
	return k.db.Set(makeKVKey(ns, key), val, pebble.NoSync)
}

// PutSync 以同步刷盘方式写入关键键值
func (k *KVStore) PutSync(ns, key string, val []byte) error {
	if k == nil {
		return nil
	}
	k.mu.RLock()
	defer k.mu.RUnlock()
	if k.closed || k.db == nil {
		return fmt.Errorf("Pebble KV is closed")
	}
	return k.db.Set(makeKVKey(ns, key), val, pebble.Sync)
}

// Get 读取原始键值副本
func (k *KVStore) Get(ns, key string) ([]byte, bool, error) {
	if k == nil {
		return nil, false, nil
	}
	k.mu.RLock()
	defer k.mu.RUnlock()
	if k.closed || k.db == nil {
		return nil, false, fmt.Errorf("Pebble KV is closed")
	}
	val, closer, err := k.db.Get(makeKVKey(ns, key))
	if errors.Is(err, pebble.ErrNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	copied := append([]byte(nil), val...)
	_ = closer.Close()
	return copied, true, nil
}

// PutCompressed 使用 zstd 压缩后写入 Pebble（适用于多 MB 会话详情与终端滚动页）
func (k *KVStore) PutCompressed(ns, key string, raw []byte) error {
	if k == nil {
		return nil
	}
	compressed := k.enc.EncodeAll(raw, make([]byte, 0, len(raw)/3+32))
	return k.Put(ns, key, compressed)
}

// GetCompressed 从 Pebble 读取并 zstd 解压
func (k *KVStore) GetCompressed(ns, key string) ([]byte, bool, error) {
	if k == nil {
		return nil, false, nil
	}
	compressed, ok, err := k.Get(ns, key)
	if err != nil || !ok {
		return nil, false, err
	}
	plain, derr := k.dec.DecodeAll(compressed, nil)
	if derr != nil {
		return nil, false, fmt.Errorf("zstd decompression failed: %w", derr)
	}
	return plain, true, nil
}

// Delete 移除单个键
func (k *KVStore) Delete(ns, key string) error {
	if k == nil {
		return nil
	}
	k.mu.RLock()
	defer k.mu.RUnlock()
	if k.closed || k.db == nil {
		return nil
	}
	return k.db.Delete(makeKVKey(ns, key), pebble.NoSync)
}

// DeletePrefix 按键前缀批量删除指定命名空间下的全部匹配键（如清除单条会话的所有 @mtime:size 历史缓存版本）
func (k *KVStore) DeletePrefix(ns, keyPrefix string) error {
	if k == nil || keyPrefix == "" {
		return nil
	}
	k.mu.RLock()
	defer k.mu.RUnlock()
	if k.closed || k.db == nil {
		return nil
	}
	start := makeKVKey(ns, keyPrefix)
	end := prefixUpperBound(start)
	if len(end) == 0 {
		end = []byte(ns + "\x01")
	}
	return k.db.DeleteRange(start, end, pebble.NoSync)
}

func prefixUpperBound(prefix []byte) []byte {
	for i := len(prefix) - 1; i >= 0; i-- {
		if prefix[i] < 0xff {
			out := make([]byte, i+1)
			copy(out, prefix[:i+1])
			out[i]++
			return out
		}
	}
	return nil
}

// DeleteNamespace 按前缀批量清理整个命名空间（如重建会话详情缓存）
func (k *KVStore) DeleteNamespace(ns string) error {
	if k == nil {
		return nil
	}
	k.mu.RLock()
	defer k.mu.RUnlock()
	if k.closed || k.db == nil {
		return nil
	}
	start := []byte(ns + "\x00")
	end := []byte(ns + "\x01")
	return k.db.DeleteRange(start, end, pebble.NoSync)
}

// Flush 将内存表刷盘至 SSTable
func (k *KVStore) Flush() error {
	if k == nil {
		return nil
	}
	k.mu.RLock()
	defer k.mu.RUnlock()
	if k.closed || k.db == nil {
		return nil
	}
	return k.db.Flush()
}

// Compact 执行全范围 LSM 压实，回收已删空间并提升读性能
func (k *KVStore) Compact() error {
	if k == nil {
		return nil
	}
	k.mu.RLock()
	defer k.mu.RUnlock()
	if k.closed || k.db == nil {
		return nil
	}
	if err := k.db.Flush(); err != nil {
		return err
	}
	return k.db.Compact(context.Background(), nil, []byte{0xff, 0xff, 0xff, 0xff}, true)
}

// DiskBytes 统计 Pebble 存储目录实际磁盘占用
func (k *KVStore) DiskBytes() int64 {
	if k == nil || k.dir == "" {
		return 0
	}
	return dirSizeBytes(k.dir)
}

// Close 优雅刷盘并关闭 Pebble 引擎与编解码器
func (k *KVStore) Close() error {
	if k == nil {
		return nil
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed {
		return nil
	}
	k.closed = true
	if k.dec != nil {
		k.dec.Close()
	}
	if k.enc != nil {
		_ = k.enc.Close()
	}
	if k.db != nil {
		_ = k.db.Flush()
		return k.db.Close()
	}
	return nil
}

func dirSizeBytes(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, ierr := d.Info(); ierr == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}
