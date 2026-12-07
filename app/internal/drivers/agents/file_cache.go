package registry

import (
	"bytes"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	agentFileCacheMaxEntries = 512
	agentFileCacheMaxBytes   = 4 << 20 // 4 MiB 单文件上限，避免缓存异常超大文件
	agentFileCacheRacyWindow = 50 * time.Millisecond
)

type cachedAgentFile struct {
	modTimeNano int64
	size        int64
	data        []byte
}

type agentFileCache struct {
	mu      sync.RWMutex
	entries map[string]cachedAgentFile
}

var defaultAgentFileCache = &agentFileCache{
	entries: make(map[string]cachedAgentFile, 64),
}

func (c *agentFileCache) readFile(path string) ([]byte, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil, os.ErrNotExist
	}
	info, err := os.Stat(trimmed)
	if err != nil {
		return nil, err
	}
	if info.IsDir() || info.Size() > agentFileCacheMaxBytes {
		return os.ReadFile(trimmed)
	}
	key := cleanComparePath(trimmed)
	modTime := info.ModTime()
	mtime := modTime.UnixNano()
	size := info.Size()
	racy := time.Since(modTime) < agentFileCacheRacyWindow

	if !racy {
		c.mu.RLock()
		if entry, ok := c.entries[key]; ok && entry.modTimeNano == mtime && entry.size == size {
			c.mu.RUnlock()
			return entry.data, nil
		}
		c.mu.RUnlock()
	}

	raw, err := os.ReadFile(trimmed)
	if err != nil {
		return nil, err
	}

	if !racy {
		c.mu.Lock()
		if c.entries == nil || len(c.entries) >= agentFileCacheMaxEntries {
			c.entries = make(map[string]cachedAgentFile, 64)
		}
		c.entries[key] = cachedAgentFile{
			modTimeNano: mtime,
			size:        size,
			data:        raw,
		}
		c.mu.Unlock()
	} else {
		c.mu.Lock()
		delete(c.entries, key)
		c.mu.Unlock()
	}
	return raw, nil
}

func (c *agentFileCache) invalidate(paths ...string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(paths) == 0 {
		clear(c.entries)
		return
	}
	for _, p := range paths {
		if key := cleanComparePath(p); key != "" {
			delete(c.entries, key)
		}
	}
}

func readCachedFile(path string) ([]byte, error) {
	return defaultAgentFileCache.readFile(path)
}

func readCachedFileTrimBOM(path string) ([]byte, error) {
	raw, err := defaultAgentFileCache.readFile(path)
	if err != nil {
		return nil, err
	}
	return bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}), nil
}

// InvalidateAgentFileCache 按路径（或无参清空全部）失效 Agent 配置文件读取缓存。
func InvalidateAgentFileCache(paths ...string) {
	defaultAgentFileCache.invalidate(paths...)
}
