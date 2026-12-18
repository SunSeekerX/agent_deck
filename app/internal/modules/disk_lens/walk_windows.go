//go:build windows

package disklens

import (
	"context"
	"encoding/binary"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	findExInfoBasic              = 1
	findExSearchNameMatch        = 0
	findFirstExLargeFetch        = 2
	fileAttrReparsePoint         = 0x0400
	fileAttrHidden               = 0x0002
	fileAttrSystem               = 0x0004
	fileAttrCompressed           = 0x0800
	fileAttrSparse               = 0x0200
	fileAttrReadOnly             = 0x0001
	ntfsDefaultCluster           = 4096
	fileListDirectory            = 0x0001
	fileIdFullDirectoryInfoClass = 38
	statusNoMoreFiles            = 0x80000006
	statusNoSuchFile             = 0xC000000F
)

var (
	procFindFirstFileExW     = kernel32DiskDLL.NewProc("FindFirstFileExW")
	procFindNextFileW        = kernel32DiskDLL.NewProc("FindNextFileW")
	procGetDiskFreeSpW       = kernel32DiskDLL.NewProc("GetDiskFreeSpaceW")
	ntdllDiskDLL             = windows.NewLazySystemDLL("ntdll.dll")
	procNtQueryDirectoryFile = ntdllDiskDLL.NewProc("NtQueryDirectoryFile")
)

// win32FindDataW 精确匹配 Windows 原生 WIN32_FIND_DATAW (592 字节)，
// 避免直接向 FindFirstFileExW 传入 588 字节的 windows.Win32finddata 造成 4 字节越界写入。
type win32FindDataW struct {
	FileAttributes    uint32
	CreationTime      windows.Filetime
	LastAccessTime    windows.Filetime
	LastWriteTime     windows.Filetime
	FileSizeHigh      uint32
	FileSizeLow       uint32
	Reserved0         uint32
	Reserved1         uint32
	FileName          [windows.MAX_PATH]uint16
	AlternateFileName [14]uint16
}

func findNextFileNativeW(handle windows.Handle, data *win32FindDataW) error {
	r, _, err := procFindNextFileW.Call(uintptr(handle), uintptr(unsafe.Pointer(data)))
	if r == 0 {
		if err != nil {
			return err
		}
		return windows.ERROR_NO_MORE_FILES
	}
	return nil
}

type ioStatusBlock struct {
	Status uintptr
	Info   uintptr
}

type walkChildItem struct {
	name        string
	flags       uint16
	modTime     int64
	logicalSize int64
	allocSize   int64
	fileID      uint64
	fullPath    string
}

// ScanWindowsWalk 使用多核工作窃取 + NtQueryDirectoryFile(FileIdFullDirectoryInformation) 并发扫描本地磁盘或目录（零提权要求），
// 精准统计真实物理占用（含压缩/稀疏文件 0 占用）并按 64-bit FileId 去重硬链接且登记硬链接组。
func ScanWindowsWalk(ctx context.Context, target ScanTarget, opts ScanOptions) (*ScanTree, error) {
	start := time.Now()
	rootPath := filepath.Clean(strings.TrimSpace(target.Path))
	clusterSize := queryClusterSize(rootPath)
	if clusterSize <= 0 {
		clusterSize = ntfsDefaultCluster
	}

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

	tree := NewScanTree(target, EngineWalk, 32768)
	var treeMu sync.Mutex
	fileIDNodes := make(map[uint64][]uint32, 8192)

	type workItem struct {
		nodeIdx uint32
		dirPath string
	}

	var (
		qMu          sync.Mutex
		qCond        = sync.NewCond(&qMu)
		queue        = make([]workItem, 0, 4096)
		active       int32
		closed       bool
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

	stopWatch := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			qMu.Lock()
			closed = true
			qMu.Unlock()
			qCond.Broadcast()
		case <-stopWatch:
		}
	}()
	defer close(stopWatch)

	var progDone chan struct{}
	if opts.OnProgress != nil {
		progDone = make(chan struct{})
		go func() {
			tk := time.NewTicker(120 * time.Millisecond)
			defer tk.Stop()
			for {
				select {
				case <-tk.C:
					opts.OnProgress(ScanProgress{
						Engine:       EngineWalk,
						FilesScanned: filesScanned.Load(),
						DirsScanned:  dirsScanned.Load(),
						BytesScanned: bytesScanned.Load(),
						ElapsedMs:    time.Since(start).Milliseconds(),
					})
				case <-progDone:
					return
				case <-ctx.Done():
					return
				}
			}
		}()
	}

	queue = append(queue, workItem{nodeIdx: 0, dirPath: rootPath})

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ntBuf := make([]byte, 64*1024)
			var localChildren []walkChildItem
			var nextWork []workItem
			for {
				it, ok := pop()
				if !ok {
					return
				}
				localChildren = localChildren[:0]
				okRead := scanWinDirWithFileID(it.dirPath, clusterSize, ntBuf, &localChildren)
				if !okRead {
					okRead = scanWinDirFast(it.dirPath, clusterSize, &localChildren)
				}
				if !okRead {
					skippedDirs.Add(1)
					doneItem()
					continue
				}
				dirsScanned.Add(1)

				nextWork = nextWork[:0]
				var localFiles uint64
				var localBytes int64

				if len(localChildren) > 0 {
					treeMu.Lock()
					for _, ch := range localChildren {
						flags := ch.flags
						alloc := ch.allocSize
						isDir := flags&FlagDir != 0
						var groupKey uint64
						if !isDir && ch.fileID != 0 {
							groupKey = ch.fileID
							if existing := fileIDNodes[groupKey]; len(existing) > 0 {
								flags |= FlagHardlink
								alloc = 0
							}
						}
						idx := tree.AddChild(it.nodeIdx, ch.name, flags, ch.modTime, ch.logicalSize, alloc)
						if groupKey != 0 {
							fileIDNodes[groupKey] = append(fileIDNodes[groupKey], idx)
						}
						if isDir && flags&FlagReparse == 0 {
							nextWork = append(nextWork, workItem{nodeIdx: idx, dirPath: ch.fullPath})
						} else if !isDir {
							localFiles++
							localBytes += alloc
						}
					}
					treeMu.Unlock()
				}

				if localFiles > 0 {
					filesScanned.Add(localFiles)
					bytesScanned.Add(localBytes)
				}
				if len(nextWork) > 0 {
					push(nextWork)
				}
				doneItem()
			}
		}()
	}
	wg.Wait()
	if progDone != nil {
		close(progDone)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	// 将存在多条硬链接的 FileId 组登记到 ScanTree，支持删除主链接时准确转移物理占用
	for fileID, grp := range fileIDNodes {
		key := FileIdentity{File: fileID}
		_, tracked := opts.KnownHardlinks[key]
		if len(grp) >= 2 || tracked {
			tree.RegisterFileLinks(grp, key)
		}
	}

	tree.SkippedDirs = skippedDirs.Load()
	tree.ElapsedMs = time.Since(start).Milliseconds()
	tree.Finalize()
	return tree, nil
}

// scanWinDirWithFileID 通过 NtQueryDirectoryFile(FileIdFullDirectoryInformation) 批量 64KB 枚举目录，
// 原生一次性获得真实 AllocationSize + 64-bit FileId（并针对稀疏/压缩文件经 GetCompressedFileSizeW 精确读取实际物理占用）。
func scanWinDirWithFileID(dirPath string, clusterSize int64, buf []byte, out *[]walkChildItem) bool {
	if procNtQueryDirectoryFile.Find() != nil {
		return false
	}
	longDir := toLongWinPath(dirPath)
	ptr, err := windows.UTF16PtrFromString(longDir)
	if err != nil {
		return false
	}
	h, err := windows.CreateFile(
		ptr,
		fileListDirectory|windows.SYNCHRONIZE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)

	base := strings.TrimRight(dirPath, `\`)
	restart := uintptr(1)
	var utf16Tmp [260]uint16
	for {
		var iosb ioStatusBlock
		st, _, _ := procNtQueryDirectoryFile.Call(
			uintptr(h),
			0, 0, 0,
			uintptr(unsafe.Pointer(&iosb)),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(len(buf)),
			fileIdFullDirectoryInfoClass,
			0, // ReturnSingleEntry = FALSE
			0, // FileName = NULL
			restart,
		)
		restart = 0
		status := uint32(st)
		if status == statusNoMoreFiles || status == statusNoSuchFile {
			return true
		}
		if int32(status) < 0 {
			// 非 NTFS 或不支持 FileIdFullDirectoryInformation 时交由调用方回退到 FindFirstFileExW
			return len(*out) > 0
		}
		if iosb.Info == 0 {
			return true
		}

		off := 0
		limit := int(iosb.Info)
		if limit > len(buf) {
			limit = len(buf)
		}
		for off+80 <= limit {
			nextOff := int(binary.LittleEndian.Uint32(buf[off : off+4]))
			lastWrite := int64(binary.LittleEndian.Uint64(buf[off+24 : off+32]))
			endOfFile := int64(binary.LittleEndian.Uint64(buf[off+40 : off+48]))
			allocSize := int64(binary.LittleEndian.Uint64(buf[off+48 : off+56]))
			attrs := binary.LittleEndian.Uint32(buf[off+56 : off+60])
			nameBytes := int(binary.LittleEndian.Uint32(buf[off+60 : off+64]))
			fileID := binary.LittleEndian.Uint64(buf[off+72 : off+80])

			if nameBytes > 0 && off+80+nameBytes <= limit {
				u16Len := nameBytes / 2
				var name string
				if u16Len <= len(utf16Tmp) {
					for k := 0; k < u16Len; k++ {
						utf16Tmp[k] = binary.LittleEndian.Uint16(buf[off+80+k*2 : off+82+k*2])
					}
					name = windows.UTF16ToString(utf16Tmp[:u16Len])
				} else {
					dyn := make([]uint16, u16Len)
					for k := 0; k < u16Len; k++ {
						dyn[k] = binary.LittleEndian.Uint16(buf[off+80+k*2 : off+82+k*2])
					}
					name = windows.UTF16ToString(dyn)
				}

				if name != "." && name != ".." && name != "" {
					isDir := attrs&windows.FILE_ATTRIBUTE_DIRECTORY != 0
					flags := buildWinAttrFlags(attrs, isDir)
					modSec := filetimeToUnixSecWalk(uint64(lastWrite))
					full := base + `\` + name
					var logic, alloc int64
					if !isDir {
						logic = maxInt64(0, endOfFile)
						alloc = maxInt64(0, allocSize)
						// 稀疏或 NTFS 压缩文件通过 GetCompressedFileSizeW 读取精确物理占用（如 64 MiB 稀疏空洞精确返回 0 B）
						if attrs&(fileAttrSparse|fileAttrCompressed) != 0 {
							alloc = GetFileAllocatedSize(full)
						}
					}
					var childFull string
					if isDir && attrs&fileAttrReparsePoint == 0 {
						childFull = full
					}
					*out = append(*out, walkChildItem{
						name:        name,
						flags:       flags,
						modTime:     modSec,
						logicalSize: logic,
						allocSize:   alloc,
						fileID:      fileID,
						fullPath:    childFull,
					})
				}
			}
			if nextOff == 0 {
				break
			}
			off += nextOff
		}
	}
}

// scanWinDirFast 回退路径：调用 FindFirstFileExW(FindExInfoBasic, FIND_FIRST_EX_LARGE_FETCH) 并对稀疏/压缩文件查真实分配量
func scanWinDirFast(dirPath string, clusterSize int64, out *[]walkChildItem) bool {
	pattern := toLongWinPath(dirPath)
	if !strings.HasSuffix(pattern, `\`) {
		pattern += `\`
	}
	pattern += `*`

	patPtr, err := windows.UTF16PtrFromString(pattern)
	if err != nil {
		return false
	}

	var fd win32FindDataW
	h, _, _ := procFindFirstFileExW.Call(
		uintptr(unsafe.Pointer(patPtr)),
		uintptr(findExInfoBasic),
		uintptr(unsafe.Pointer(&fd)),
		uintptr(findExSearchNameMatch),
		0,
		uintptr(findFirstExLargeFetch),
	)
	handle := windows.Handle(h)
	if handle == windows.InvalidHandle || handle == 0 {
		return false
	}
	defer windows.FindClose(handle)

	base := strings.TrimRight(dirPath, `\`)
	for {
		name := windows.UTF16ToString(fd.FileName[:])
		if name != "." && name != ".." && name != "" {
			attrs := fd.FileAttributes
			isDir := attrs&windows.FILE_ATTRIBUTE_DIRECTORY != 0
			flags := buildWinAttrFlags(attrs, isDir)
			modSec := fd.LastWriteTime.Nanoseconds() / 1e9
			full := base + `\` + name
			var logic, alloc int64
			if !isDir {
				logic = int64(uint64(fd.FileSizeHigh)<<32 | uint64(fd.FileSizeLow))
				if attrs&(fileAttrSparse|fileAttrCompressed) != 0 {
					alloc = GetFileAllocatedSize(full)
				} else if logic > 0 {
					alloc = ((logic + clusterSize - 1) / clusterSize) * clusterSize
				}
			}
			var childFull string
			if isDir && attrs&fileAttrReparsePoint == 0 {
				childFull = full
			}
			*out = append(*out, walkChildItem{
				name:        name,
				flags:       flags,
				modTime:     modSec,
				logicalSize: logic,
				allocSize:   alloc,
				fullPath:    childFull,
			})
		}
		if err := findNextFileNativeW(handle, &fd); err != nil {
			break
		}
	}
	return true
}

func buildWinAttrFlags(attrs uint32, isDir bool) uint16 {
	var flags uint16
	if isDir {
		flags |= FlagDir
	}
	if attrs&fileAttrHidden != 0 {
		flags |= FlagHidden
	}
	if attrs&fileAttrSystem != 0 {
		flags |= FlagSystem
	}
	if attrs&fileAttrCompressed != 0 {
		flags |= FlagCompressed
	}
	if attrs&fileAttrSparse != 0 {
		flags |= FlagSparse
	}
	if attrs&fileAttrReparsePoint != 0 {
		flags |= FlagReparse
	}
	if attrs&fileAttrReadOnly != 0 {
		flags |= FlagReadOnly
	}
	return flags
}

func filetimeToUnixSecWalk(ft uint64) int64 {
	const epochDiff = 116444736000000000
	if ft <= epochDiff {
		return 0
	}
	return int64((ft - epochDiff) / 10000000)
}

func toLongWinPath(p string) string {
	if strings.HasPrefix(p, `\\?\`) {
		return p
	}
	if strings.HasPrefix(p, `\\`) {
		return `\\?\UNC\` + strings.TrimPrefix(p, `\\`)
	}
	if len(p) >= 2 && p[1] == ':' {
		return `\\?\` + p
	}
	return p
}

func queryClusterSize(p string) int64 {
	if len(p) < 2 || p[1] != ':' {
		return ntfsDefaultCluster
	}
	root := strings.ToUpper(p[:2]) + `\`
	ptr, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return ntfsDefaultCluster
	}
	var spc, bps, freeCl, totalCl uint32
	r, _, _ := procGetDiskFreeSpW.Call(
		uintptr(unsafe.Pointer(ptr)),
		uintptr(unsafe.Pointer(&spc)),
		uintptr(unsafe.Pointer(&bps)),
		uintptr(unsafe.Pointer(&freeCl)),
		uintptr(unsafe.Pointer(&totalCl)),
	)
	if r == 0 || spc == 0 || bps == 0 {
		return ntfsDefaultCluster
	}
	return int64(spc) * int64(bps)
}
