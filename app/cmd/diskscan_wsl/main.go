//go:build linux

package main

import (
	"bufio"
	"encoding/binary"
	"flag"
	"fmt"
	"os"
	"path"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	wireMagic = "ADDS"
	wireVer   = uint8(2)

	wireFrameProgress  uint8 = 1
	wireFrameNode      uint8 = 2
	wireFrameVolume    uint8 = 3
	wireFrameError     uint8 = 4
	wireFrameDone      uint8 = 5
	wireFrameFileLinks uint8 = 8

	flagDir      uint16 = 1 << 0
	flagHidden   uint16 = 1 << 1
	flagHardlink uint16 = 1 << 5
	flagReparse  uint16 = 1 << 6
)

type scannedEntry struct {
	id      uint32
	parent  uint32
	flags   uint16
	modTime int64
	logic   int64
	alloc   int64
	name    string
	full    string
}

type workDir struct {
	id   uint32
	path string
}

type inodeKey struct {
	dev uint64
	ino uint64
}

type inodeShard struct {
	mu   sync.Mutex
	seen map[inodeKey][]uint32
}

const numInodeShards = 64

type inodeDedup struct {
	shards [numInodeShards]inodeShard
}

func newInodeDedup() *inodeDedup {
	d := &inodeDedup{}
	for i := range d.shards {
		d.shards[i].seen = make(map[inodeKey][]uint32, 64)
	}
	return d
}

// markFirst 返回 true 表示该硬链接首次出现（计入磁盘占用），false 表示重复硬链接
func (d *inodeDedup) markFirst(dev, ino uint64, id uint32) bool {
	sh := &d.shards[(ino^(dev*0x9e3779b97f4a7c15))&(numInodeShards-1)]
	key := inodeKey{dev: dev, ino: ino}
	sh.mu.Lock()
	_, exists := sh.seen[key]
	sh.seen[key] = append(sh.seen[key], id)
	sh.mu.Unlock()
	return !exists
}

type streamOut struct {
	mu  sync.Mutex
	bw  *bufio.Writer
	buf []byte
}

func newStreamOut() (*streamOut, error) {
	bw := bufio.NewWriterSize(os.Stdout, 256*1024)
	if _, err := bw.WriteString(wireMagic); err != nil {
		return nil, err
	}
	if err := bw.WriteByte(wireVer); err != nil {
		return nil, err
	}
	return &streamOut{
		bw:  bw,
		buf: make([]byte, 0, 128*1024),
	}, nil
}

func (s *streamOut) writeFrameLocked(fType uint8, payload []byte) error {
	var hdr [5]byte
	hdr[0] = fType
	binary.LittleEndian.PutUint32(hdr[1:5], uint32(len(payload)))
	if _, err := s.bw.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := s.bw.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

func (s *streamOut) writeNodes(entries []scannedEntry) error {
	if len(entries) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	const batch = 2048
	for off := 0; off < len(entries); off += batch {
		end := off + batch
		if end > len(entries) {
			end = len(entries)
		}
		sub := entries[off:end]
		s.buf = s.buf[:0]
		s.buf = binary.LittleEndian.AppendUint32(s.buf, uint32(len(sub)))
		for _, e := range sub {
			name := e.name
			if len(name) > 0xFFFF {
				name = name[:0xFFFF]
			}
			s.buf = binary.LittleEndian.AppendUint32(s.buf, e.id)
			s.buf = binary.LittleEndian.AppendUint32(s.buf, e.parent)
			s.buf = binary.LittleEndian.AppendUint16(s.buf, e.flags)
			s.buf = binary.LittleEndian.AppendUint64(s.buf, uint64(e.modTime))
			s.buf = binary.LittleEndian.AppendUint64(s.buf, uint64(e.logic))
			s.buf = binary.LittleEndian.AppendUint64(s.buf, uint64(e.alloc))
			s.buf = binary.LittleEndian.AppendUint16(s.buf, uint16(len(name)))
			s.buf = append(s.buf, name...)
		}
		if err := s.writeFrameLocked(wireFrameNode, s.buf); err != nil {
			return err
		}
	}
	return nil
}

func (s *streamOut) writeFileLinks(d *inodeDedup) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buf = s.buf[:0]
	for i := range d.shards {
		for key, ids := range d.shards[i].seen {
			s.buf = binary.LittleEndian.AppendUint64(s.buf, key.dev)
			s.buf = binary.LittleEndian.AppendUint64(s.buf, key.ino)
			s.buf = binary.LittleEndian.AppendUint32(s.buf, uint32(len(ids)))
			for _, id := range ids {
				s.buf = binary.LittleEndian.AppendUint32(s.buf, id)
			}
			if len(s.buf) >= 256*1024 {
				if err := s.writeFrameLocked(wireFrameFileLinks, s.buf); err != nil {
					return err
				}
				s.buf = s.buf[:0]
			}
		}
	}
	if len(s.buf) > 0 {
		return s.writeFrameLocked(wireFrameFileLinks, s.buf)
	}
	return nil
}

func (s *streamOut) writeProgress(files, dirs uint64, bytes int64) {
	var p [28]byte
	binary.LittleEndian.PutUint64(p[0:8], files)
	binary.LittleEndian.PutUint64(p[8:16], dirs)
	binary.LittleEndian.PutUint64(p[16:24], uint64(bytes))
	binary.LittleEndian.PutUint32(p[24:28], 0)
	s.mu.Lock()
	_ = s.writeFrameLocked(wireFrameProgress, p[:])
	_ = s.bw.Flush()
	s.mu.Unlock()
}

func (s *streamOut) writeVolume(total, used, available int64, skipped uint32) {
	var p [28]byte
	binary.LittleEndian.PutUint64(p[0:8], uint64(total))
	binary.LittleEndian.PutUint64(p[8:16], uint64(available))
	binary.LittleEndian.PutUint32(p[16:20], skipped)
	binary.LittleEndian.PutUint64(p[20:28], uint64(used))
	s.mu.Lock()
	_ = s.writeFrameLocked(wireFrameVolume, p[:])
	s.mu.Unlock()
}

func (s *streamOut) writeError(msg string) {
	s.mu.Lock()
	_ = s.writeFrameLocked(wireFrameError, []byte(msg))
	_ = s.bw.Flush()
	s.mu.Unlock()
}

func (s *streamOut) writeDone(elapsedMs int64) {
	var p [8]byte
	binary.LittleEndian.PutUint64(p[0:8], uint64(elapsedMs))
	s.mu.Lock()
	_ = s.writeFrameLocked(wireFrameDone, p[:])
	_ = s.bw.Flush()
	s.mu.Unlock()
}

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "-inspect" || os.Args[1] == "-remove") {
		if err := runFileOperations(os.Args[1] == "-remove"); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	var (
		rootPath   string
		excludeMnt bool
		workers    int
	)
	flag.StringVar(&rootPath, "root", "/", "root directory to scan")
	flag.BoolVar(&excludeMnt, "exclude-mnt", true, "skip /mnt/<drive> Windows mounts and WSLg virtual mounts")
	flag.IntVar(&workers, "workers", 0, "worker goroutine count")
	flag.Parse()

	start := time.Now()
	if rootPath == "" {
		rootPath = "/"
	}
	rootPath = path.Clean(rootPath)
	if workers <= 0 {
		workers = runtime.NumCPU() * 2
		if workers < 4 {
			workers = 4
		}
		if workers > 16 {
			workers = 16
		}
	}

	out, err := newStreamOut()
	if err != nil {
		os.Exit(1)
	}

	var sfs unix.Statfs_t
	var volTotal, volUsed, volFree int64
	if serr := unix.Statfs("/", &sfs); serr == nil && sfs.Bsize > 0 {
		volTotal = int64(sfs.Blocks) * int64(sfs.Bsize)
		volUsed = int64(sfs.Blocks-sfs.Bfree) * int64(sfs.Bsize)
		volFree = int64(sfs.Bavail) * int64(sfs.Bsize)
	}

	// 判断根文件系统的 dev 号，用于跨虚拟文件系统（procfs/sysfs/devtmpfs/9p）精准防护
	var rootStat unix.Stat_t
	var rootDev uint64
	hasRootDev := false
	if serr := unix.Lstat(rootPath, &rootStat); serr == nil {
		rootDev = uint64(rootStat.Dev)
		hasRootDev = true
	} else {
		out.writeError(fmt.Sprintf("stat %s: %v", rootPath, serr))
		os.Exit(1)
	}

	var (
		nextID       atomic.Uint32
		filesScanned atomic.Uint64
		dirsScanned  atomic.Uint64
		bytesScanned atomic.Int64
		skippedDirs  atomic.Uint32
		statxBroken  atomic.Bool
		dedup        = newInodeDedup()

		qMu    sync.Mutex
		qCond  = sync.NewCond(&qMu)
		queue  = []workDir{{id: 0, path: rootPath}}
		active int32
		closed bool
	)

	push := func(items []workDir) {
		if len(items) == 0 {
			return
		}
		qMu.Lock()
		queue = append(queue, items...)
		qMu.Unlock()
		qCond.Broadcast()
	}

	pop := func() (workDir, bool) {
		qMu.Lock()
		defer qMu.Unlock()
		for len(queue) == 0 {
			if closed || active == 0 {
				closed = true
				qCond.Broadcast()
				return workDir{}, false
			}
			qCond.Wait()
		}
		n := len(queue) - 1
		it := queue[n]
		queue = queue[:n]
		active++
		return it, true
	}

	doneOne := func() {
		qMu.Lock()
		active--
		if active == 0 && len(queue) == 0 {
			closed = true
			qCond.Broadcast()
		}
		qMu.Unlock()
	}

	progStop := make(chan struct{})
	go func() {
		tk := time.NewTicker(100 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-tk.C:
				out.writeProgress(filesScanned.Load(), dirsScanned.Load(), bytesScanned.Load())
			case <-progStop:
				return
			}
		}
	}()

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dentBuf := make([]byte, 64*1024)
			entries := make([]scannedEntry, 0, 128)
			nextDirs := make([]workDir, 0, 32)
			for {
				wd, ok := pop()
				if !ok {
					return
				}
				entries = entries[:0]
				nextDirs = nextDirs[:0]

				fd, oerr := unix.Open(wd.path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
				if oerr != nil {
					skippedDirs.Add(1)
					doneOne()
					continue
				}
				dirsScanned.Add(1)

				var localFiles uint64
				var localBytes int64
				for {
					n, gerr := unix.Getdents(fd, dentBuf)
					if gerr != nil || n <= 0 {
						break
					}
					for pos := 0; pos < n; {
						reclen := int(*(*uint16)(unsafe.Pointer(&dentBuf[pos+16])))
						if reclen <= 0 || pos+reclen > n {
							break
						}
						nameBytes := dentBuf[pos+19 : pos+reclen]
						nul := 0
						for nul < len(nameBytes) && nameBytes[nul] != 0 {
							nul++
						}
						name := string(nameBytes[:nul])
						pos += reclen
						if name == "" || name == "." || name == ".." {
							continue
						}

						var childPath string
						if wd.path == "/" {
							childPath = "/" + name
						} else {
							childPath = wd.path + "/" + name
						}
						if shouldSkipLinuxPath(childPath, excludeMnt) {
							continue
						}

						isDir, isLink, modSec, logic, alloc, nlink, dev, ino, okStat := statEntryFast(fd, name, &statxBroken)
						if !okStat {
							continue
						}

						// 当从 "/" 扫描时，跳过跨越到非根设备（如伪文件系统或 Windows 9p 盘）的目录
						if rootPath == "/" && excludeMnt && isDir && hasRootDev && dev != rootDev && isVirtualOrMountRoot(childPath) {
							continue
						}

						var flags uint16
						if isDir {
							flags |= flagDir
						}
						if isLink {
							flags |= flagReparse
						}
						if name[0] == '.' {
							flags |= flagHidden
						}
						id := nextID.Add(1)
						if !isDir && !isLink && nlink > 1 {
							if !dedup.markFirst(dev, ino, id) {
								alloc = 0
								flags |= flagHardlink
							}
						}

						entries = append(entries, scannedEntry{
							id:      id,
							parent:  wd.id,
							flags:   flags,
							modTime: modSec,
							logic:   logic,
							alloc:   alloc,
							name:    name,
							full:    childPath,
						})
						if isDir && !isLink {
							nextDirs = append(nextDirs, workDir{id: id, path: childPath})
						} else if !isDir {
							localFiles++
							localBytes += alloc
						}
					}
				}
				_ = unix.Close(fd)

				// 严格先将本目录所有子节点（含子目录）写出到流，再把子目录入队，数学上保证流中父节点永远先于子节点
				if len(entries) > 0 {
					_ = out.writeNodes(entries)
				}
				if localFiles > 0 {
					filesScanned.Add(localFiles)
					bytesScanned.Add(localBytes)
				}
				if len(nextDirs) > 0 {
					push(nextDirs)
				}
				doneOne()
			}
		}()
	}
	wg.Wait()
	close(progStop)

	if err := out.writeFileLinks(dedup); err != nil {
		os.Exit(1)
	}
	out.writeVolume(volTotal, volUsed, volFree, skippedDirs.Load())
	out.writeDone(time.Since(start).Milliseconds())
}

func statEntryFast(dirFD int, name string, statxBroken *atomic.Bool) (isDir, isLink bool, modSec, logic, alloc int64, nlink uint32, dev, ino uint64, ok bool) {
	if !statxBroken.Load() {
		var stx unix.Statx_t
		err := unix.Statx(
			dirFD,
			name,
			unix.AT_SYMLINK_NOFOLLOW|unix.AT_STATX_DONT_SYNC,
			unix.STATX_TYPE|unix.STATX_SIZE|unix.STATX_BLOCKS|unix.STATX_MTIME|unix.STATX_NLINK|unix.STATX_INO,
			&stx,
		)
		if err == nil {
			ft := stx.Mode & unix.S_IFMT
			isDir = ft == unix.S_IFDIR
			isLink = ft == unix.S_IFLNK
			modSec = stx.Mtime.Sec
			if !isDir && !isLink {
				logic = int64(stx.Size)
				alloc = int64(stx.Blocks) * 512
			}
			dev = unix.Mkdev(stx.Dev_major, stx.Dev_minor)
			return isDir, isLink, modSec, logic, alloc, stx.Nlink, dev, stx.Ino, true
		}
		if err == unix.ENOSYS || err == unix.EPERM {
			statxBroken.Store(true)
		} else {
			return false, false, 0, 0, 0, 0, 0, 0, false
		}
	}

	var st unix.Stat_t
	if err := unix.Fstatat(dirFD, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return false, false, 0, 0, 0, 0, 0, 0, false
	}
	ft := st.Mode & unix.S_IFMT
	isDir = ft == unix.S_IFDIR
	isLink = ft == unix.S_IFLNK
	modSec = st.Mtim.Sec
	if !isDir && !isLink {
		logic = st.Size
		alloc = st.Blocks * 512
	}
	return isDir, isLink, modSec, logic, alloc, uint32(st.Nlink), uint64(st.Dev), st.Ino, true
}

func shouldSkipLinuxPath(p string, excludeMnt bool) bool {
	switch p {
	case "/proc", "/sys", "/dev", "/run", "/mnt/wsl", "/mnt/wslg":
		return true
	}
	if excludeMnt && strings.HasPrefix(p, "/mnt/") {
		// 跳过 /mnt/c, /mnt/d 等 Windows 宿主机盘符挂载，防止与 Windows 磁盘重复统计或走 9P 拖慢
		rest := p[len("/mnt/"):]
		if len(rest) == 1 && ((rest[0] >= 'a' && rest[0] <= 'z') || (rest[0] >= 'A' && rest[0] <= 'Z')) {
			return true
		}
	}
	return false
}

func isVirtualOrMountRoot(p string) bool {
	return p == "/mnt" || strings.HasPrefix(p, "/mnt/") || p == "/media" || p == "/snap" || p == "/init"
}
