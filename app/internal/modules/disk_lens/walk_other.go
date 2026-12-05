//go:build !windows

package disklens

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// ScanWindowsWalk 在非 Windows 环境下回退为多核并发目录遍历（支持 Linux/macOS 单元测试与基准验证）
func ScanWindowsWalk(ctx context.Context, target ScanTarget, opts ScanOptions) (*ScanTree, error) {
	start := time.Now()
	rootPath := filepath.Clean(target.Path)
	workers := opts.Workers
	if workers <= 0 {
		workers = runtime.NumCPU() * 2
		if workers < 4 {
			workers = 4
		}
		if workers > 16 {
			workers = 16
		}
	}

	tree := NewScanTree(target, EngineWalk, 4096)
	var treeMu sync.Mutex

	type workItem struct {
		nodeIdx uint32
		dirPath string
	}
	type devIno struct {
		dev uint64
		ino uint64
	}

	var (
		qMu          sync.Mutex
		qCond        = sync.NewCond(&qMu)
		queue        = []workItem{{nodeIdx: 0, dirPath: rootPath}}
		active       int32
		closed       bool
		hardlinkMu   sync.Mutex
		seenInodes   = make(map[devIno]struct{}, 1024)
		filesScanned atomic.Uint64
		dirsScanned  atomic.Uint64
		bytesScanned atomic.Int64
		skippedDirs  atomic.Uint32
	)

	push := func(items []workItem) {
		qMu.Lock()
		queue = append(queue, items...)
		qMu.Unlock()
		qCond.Broadcast()
	}

	pop := func() (workItem, bool) {
		qMu.Lock()
		defer qMu.Unlock()
		for len(queue) == 0 {
			if closed || active == 0 || ctx.Err() != nil {
				closed = true
				qCond.Broadcast()
				return workItem{}, false
			}
			qCond.Wait()
		}
		if ctx.Err() != nil {
			closed = true
			qCond.Broadcast()
			return workItem{}, false
		}
		n := len(queue) - 1
		it := queue[n]
		queue = queue[:n]
		active++
		return it, true
	}

	doneItem := func() {
		qMu.Lock()
		active--
		if active == 0 && len(queue) == 0 {
			closed = true
			qCond.Broadcast()
		}
		qMu.Unlock()
	}

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				it, ok := pop()
				if !ok {
					return
				}
				entries, err := os.ReadDir(it.dirPath)
				if err != nil {
					skippedDirs.Add(1)
					doneItem()
					continue
				}
				dirsScanned.Add(1)

				var next []workItem
				for _, e := range entries {
					name := e.Name()
					full := filepath.Join(it.dirPath, name)
					fi, serr := os.Lstat(full)
					if serr != nil {
						continue
					}
					mode := fi.Mode()
					var flags uint16
					if mode&os.ModeSymlink != 0 {
						flags |= FlagReparse
					}
					if fi.IsDir() {
						flags |= FlagDir
					}
					var logic, alloc int64
					if !fi.IsDir() && mode&os.ModeSymlink == 0 {
						logic = fi.Size()
						alloc = logic
						if st, ok := fi.Sys().(*syscall.Stat_t); ok {
							alloc = st.Blocks * 512
							if st.Nlink > 1 {
								key := devIno{dev: uint64(st.Dev), ino: uint64(st.Ino)}
								hardlinkMu.Lock()
								if _, exists := seenInodes[key]; exists {
									alloc = 0
									flags |= FlagHardlink
								} else {
									seenInodes[key] = struct{}{}
								}
								hardlinkMu.Unlock()
							}
						}
					}
					treeMu.Lock()
					idx := tree.AddChild(it.nodeIdx, name, flags, fi.ModTime().Unix(), logic, alloc)
					treeMu.Unlock()
					if fi.IsDir() && mode&os.ModeSymlink == 0 {
						next = append(next, workItem{nodeIdx: idx, dirPath: full})
					} else if !fi.IsDir() {
						filesScanned.Add(1)
						bytesScanned.Add(alloc)
					}
				}
				if len(next) > 0 {
					push(next)
				}
				doneItem()
			}
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	tree.SkippedDirs = skippedDirs.Load()
	tree.ElapsedMs = time.Since(start).Milliseconds()
	tree.Finalize()
	return tree, nil
}
