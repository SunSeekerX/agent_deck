//go:build windows

package disklens

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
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
	diskFileBasicInfoClass       = 0
	diskFileStandardInfoClass    = 1
	diskFileDispInfoClass        = 4
	diskFileCompressionInfoClass = 5
	diskFileDispInfoExClass      = 21

	diskFileDispDelete         = 0x00000001
	diskFileDispPosixSemantics = 0x00000002
	diskFileDispIgnoreReadonly = 0x00000010

	fileDirectoryInfoClass = 1
)

type diskFileBasicInfo struct {
	CreationTime   int64
	LastAccessTime int64
	LastWriteTime  int64
	ChangeTime     int64
	FileAttributes uint32
	_pad           uint32
}

type diskFileStandardInfo struct {
	AllocationSize int64
	EndOfFile      int64
	NumberOfLinks  uint32
	DeletePending  byte
	Directory      byte
	_pad           [2]byte
}

type diskFileCompressionInfo struct {
	CompressedFileSize   int64
	CompressionFormat    uint16
	CompressionUnitShift byte
	ChunkShift           byte
	ClusterShift         byte
	Reserved             [3]byte
}

type diskFileDispositionInfo struct {
	DeleteFile byte
}

type diskFileDispositionInfoEx struct {
	Flags uint32
}

type deleteItemCounters struct {
	filesDeleted atomic.Uint64
	dirsDeleted  atomic.Uint64
	bytesFreed   atomic.Int64
}

type deleteProgressTracker struct {
	itemsTotal   int
	itemsDone    atomic.Int32
	recycled     atomic.Int32
	recycleDone  []atomic.Bool
	itemDone     []atomic.Bool
	filesDeleted atomic.Uint64
	dirsDeleted  atomic.Uint64
	bytesFreed   atomic.Int64
	currentPath  atomic.Pointer[string]
	lastPathAt   atomic.Int64 // UnixNano 节流路径拼接，避免每删一文件都拼接完整路径
	permanent    bool
	startedAt    time.Time
}

func newDeleteProgressTracker(itemsTotal int, permanent bool) *deleteProgressTracker {
	n := itemsTotal
	if n < 0 {
		n = 0
	}
	var recycleDone []atomic.Bool
	if !permanent {
		recycleDone = make([]atomic.Bool, n)
	}
	return &deleteProgressTracker{recycleDone: recycleDone,
		itemsTotal: n,
		itemDone:   make([]atomic.Bool, n),
		permanent:  permanent,
		startedAt:  time.Now(),
	}
}

func (t *deleteProgressTracker) setCurrentPath(p string) {
	if t == nil || p == "" {
		return
	}
	cp := p
	t.currentPath.Store(&cp)
}

func (t *deleteProgressTracker) maybeUpdateCurrentPath(fn func() string) {
	if t == nil || fn == nil {
		return
	}
	now := time.Now().UnixNano()
	prev := t.lastPathAt.Load()
	if now-prev < int64(45*time.Millisecond) {
		return
	}
	if t.lastPathAt.CompareAndSwap(prev, now) {
		if p := fn(); p != "" {
			t.setCurrentPath(p)
		}
	}
}

func (t *deleteProgressTracker) recordFile(freedBytes int64, pathFn func() string, item *deleteItemCounters) {
	if item != nil {
		item.filesDeleted.Add(1)
		if freedBytes > 0 {
			item.bytesFreed.Add(freedBytes)
		}
	}
	if t == nil {
		return
	}
	t.filesDeleted.Add(1)
	if freedBytes > 0 {
		t.bytesFreed.Add(freedBytes)
	}
	t.maybeUpdateCurrentPath(pathFn)
}

func (t *deleteProgressTracker) recordDir(pathFn func() string, item *deleteItemCounters) {
	if item != nil {
		item.dirsDeleted.Add(1)
	}
	if t == nil {
		return
	}
	t.dirsDeleted.Add(1)
	t.maybeUpdateCurrentPath(pathFn)
}

func (t *deleteProgressTracker) markItemDone() {
	if t == nil {
		return
	}
	cur := t.itemsDone.Add(1)
	if t.itemsTotal > 0 && int(cur) > t.itemsTotal {
		t.itemsDone.Store(int32(t.itemsTotal))
	}
}

// markItemDoneOnce 按顶层项下标幂等递增完成计数，彻底杜绝 COM 回调与外层收尾重复计数导致 ItemsDone > ItemsTotal。
func (t *deleteProgressTracker) markItemDoneOnce(idx int) {
	if t == nil {
		return
	}
	if idx >= 0 && idx < len(t.itemDone) {
		if t.itemDone[idx].Swap(true) {
			return
		}
	}
	t.markItemDone()
}

func (t *deleteProgressTracker) markRecycled(idx int) {
	if t != nil && idx >= 0 && idx < len(t.recycleDone) && !t.recycleDone[idx].Swap(true) {
		t.recycled.Add(1)
	}
}

func (t *deleteProgressTracker) snapshot() DeleteProgress {
	if t == nil {
		return DeleteProgress{}
	}
	cur := ""
	if ptr := t.currentPath.Load(); ptr != nil {
		cur = *ptr
	}
	return DeleteProgress{
		ItemsTotal:    t.itemsTotal,
		ItemsRecycled: int(t.recycled.Load()),
		ItemsDone:     int(t.itemsDone.Load()),
		FilesDeleted:  t.filesDeleted.Load(),
		DirsDeleted:   t.dirsDeleted.Load(),
		BytesFreed:    t.bytesFreed.Load(),
		CurrentPath:   cur,
		Permanent:     t.permanent,
		ElapsedMs:     time.Since(t.startedAt).Milliseconds(),
	}
}

func startDeleteProgressPump(ctx context.Context, tracker *deleteProgressTracker, onProgress func(DeleteProgress)) func() {
	if tracker == nil || onProgress == nil {
		return func() {}
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	var once sync.Once
	go func() {
		defer close(done)
		tk := time.NewTicker(65 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-tk.C:
				onProgress(tracker.snapshot())
			case <-stop:
				return
			case <-ctx.Done():
				return
			}
		}
	}()
	return func() {
		once.Do(func() {
			close(stop)
			<-done
		})
	}
}

func normalizeDeleteWorkers(requested int) int {
	if requested > 0 {
		if requested > 16 {
			return 16
		}
		return requested
	}
	n := runtime.NumCPU()
	if n < 4 {
		return 4
	}
	if n > 8 {
		return 8
	}
	return n
}

func ntErrToWinErr(err error) error {
	if err == nil {
		return nil
	}
	var st windows.NTStatus
	if errors.As(err, &st) {
		return st.Errno()
	}
	return err
}

func isWinNotExistErr(err error) bool {
	return errors.Is(err, windows.ERROR_FILE_NOT_FOUND) ||
		errors.Is(err, windows.ERROR_PATH_NOT_FOUND) ||
		os.IsNotExist(err)
}

func isWinSharingLockedErr(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}

func captureWinIdentityFromPath(cleanPath string) *DeleteTargetIdentity {
	longPath := toLongWinPath(filepath.Clean(cleanPath))
	u16, err := windows.UTF16PtrFromString(longPath)
	if err != nil {
		return &DeleteTargetIdentity{Valid: false, CaptureErr: true}
	}
	h, err := windows.CreateFile(
		u16,
		windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		if isWinNotExistErr(err) {
			return &DeleteTargetIdentity{Valid: false, Missing: true}
		}
		return &DeleteTargetIdentity{Valid: false, CaptureErr: true}
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return &DeleteTargetIdentity{Valid: false, CaptureErr: true}
	}
	return identityFromByHandleInfo(info)
}

func identityFromByHandleInfo(info windows.ByHandleFileInformation) *DeleteTargetIdentity {
	return &DeleteTargetIdentity{
		Valid:          true,
		IsWSL:          false,
		VolumeSerial:   info.VolumeSerialNumber,
		FileIndex:      uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow),
		CreationTimeNS: info.CreationTime.Nanoseconds(),
		IsDir:          info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0,
		IsReparse:      info.FileAttributes&fileAttrReparsePoint != 0,
	}
}

func winIdentityMatchesStrict(info windows.ByHandleFileInformation, expected *DeleteTargetIdentity, requireIdentity bool) bool {
	if expected == nil {
		return !requireIdentity
	}
	if expected.IsWSL {
		return !requireIdentity
	}
	// 若采集时文件不存在或采集失败，但此刻目标路径上存在对象，必为未经确认的新文件或无法核验，必须拒删！
	if !expected.Valid {
		return false
	}
	actual := identityFromByHandleInfo(info)
	return actual.VolumeSerial == expected.VolumeSerial &&
		actual.FileIndex == expected.FileIndex &&
		actual.CreationTimeNS == expected.CreationTimeNS &&
		actual.IsDir == expected.IsDir &&
		actual.IsReparse == expected.IsReparse
}

func verifyWinPathIdentityStrict(cleanPath string, expected *DeleteTargetIdentity, requireIdentity bool) error {
	if expected == nil && !requireIdentity {
		return nil
	}
	if expected != nil && expected.IsWSL {
		if requireIdentity {
			return &os.PathError{Op: "verify", Path: cleanPath, Err: ErrTargetIdentityMismatch}
		}
		return nil
	}
	actual := captureWinIdentityFromPath(cleanPath)
	if actual == nil || actual.Missing {
		if expected != nil && expected.CaptureErr {
			return &os.PathError{Op: "verify", Path: cleanPath, Err: ErrTargetIdentityMismatch}
		}
		return nil
	}
	if actual.CaptureErr || !actual.Valid {
		return &os.PathError{Op: "verify", Path: cleanPath, Err: ErrTargetIdentityMismatch}
	}
	if expected == nil || !expected.Valid {
		// 目标路径上存在文件，但确认时目标不存在或采集失败 -> 坚决拒绝误删新文件
		return &os.PathError{Op: "verify", Path: cleanPath, Err: ErrTargetIdentityMismatch}
	}
	if actual.VolumeSerial != expected.VolumeSerial ||
		actual.FileIndex != expected.FileIndex ||
		actual.CreationTimeNS != expected.CreationTimeNS ||
		actual.IsDir != expected.IsDir ||
		actual.IsReparse != expected.IsReparse {
		return &os.PathError{Op: "verify", Path: cleanPath, Err: ErrTargetIdentityMismatch}
	}
	return nil
}

type winHardlinkKey struct {
	vol uint32
	idx uint64
}

type winHardlinkEntry struct {
	initialLinks uint32
	deletedCount uint32
	physBytes    int64
	credited     bool
}

// hardlinkFreedTracker 在多 worker 并发删除同一底层文件的全部硬链接时精确核算物理释放空间：
// - 只要仍有未删副本，返回 0；
// - 全部硬链接在任意并发交错顺序下被删空时，精确计入一次物理占用（零少算、零重复算）。
type hardlinkFreedTracker struct {
	hasMulti atomic.Bool
	mu       sync.Mutex
	entries  map[winHardlinkKey]*winHardlinkEntry
}

func newHardlinkFreedTracker() *hardlinkFreedTracker {
	return &hardlinkFreedTracker{}
}

type handleFreedProbe struct {
	key       winHardlinkKey
	hasKey    bool
	nLinks    uint32
	physBytes int64
}

func probeHandleFreedInfo(h windows.Handle, info windows.ByHandleFileInformation, hl *hardlinkFreedTracker) handleFreedProbe {
	var std diskFileStandardInfo
	if err := windows.GetFileInformationByHandleEx(
		h,
		diskFileStandardInfoClass,
		(*byte)(unsafe.Pointer(&std)),
		uint32(unsafe.Sizeof(std)),
	); err != nil {
		return handleFreedProbe{}
	}
	phys := maxInt64(0, std.AllocationSize)
	if info.FileAttributes&(fileAttrCompressed|fileAttrSparse) != 0 {
		var comp diskFileCompressionInfo
		if err := windows.GetFileInformationByHandleEx(
			h,
			diskFileCompressionInfoClass,
			(*byte)(unsafe.Pointer(&comp)),
			uint32(unsafe.Sizeof(comp)),
		); err == nil {
			phys = maxInt64(0, comp.CompressedFileSize)
		}
	}
	p := handleFreedProbe{
		key:       winHardlinkKey{vol: info.VolumeSerialNumber, idx: uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow)},
		hasKey:    info.VolumeSerialNumber != 0 || info.FileIndexHigh != 0 || info.FileIndexLow != 0,
		nLinks:    std.NumberOfLinks,
		physBytes: phys,
	}
	if hl != nil && p.hasKey && p.nLinks > 1 {
		hl.hasMulti.Store(true)
		hl.mu.Lock()
		if hl.entries == nil {
			hl.entries = make(map[winHardlinkKey]*winHardlinkEntry, 32)
		}
		ent := hl.entries[p.key]
		if ent == nil {
			ent = &winHardlinkEntry{initialLinks: p.nLinks, physBytes: p.physBytes}
			hl.entries[p.key] = ent
		} else {
			if p.nLinks > ent.initialLinks {
				ent.initialLinks = p.nLinks
			}
			if p.physBytes > ent.physBytes {
				ent.physBytes = p.physBytes
			}
		}
		hl.mu.Unlock()
	}
	return p
}

func (hl *hardlinkFreedTracker) resolveDeletedBytes(p handleFreedProbe) int64 {
	if p.physBytes <= 0 {
		return 0
	}
	if p.nLinks <= 1 {
		if hl == nil || !p.hasKey || !hl.hasMulti.Load() {
			return p.physBytes
		}
		hl.mu.Lock()
		defer hl.mu.Unlock()
		ent := hl.entries[p.key]
		if ent == nil {
			return p.physBytes
		}
		if ent.credited {
			return 0
		}
		ent.credited = true
		return maxInt64(ent.physBytes, p.physBytes)
	}
	if hl == nil || !p.hasKey {
		return 0
	}
	hl.mu.Lock()
	defer hl.mu.Unlock()
	if hl.entries == nil {
		hl.entries = make(map[winHardlinkKey]*winHardlinkEntry, 32)
	}
	ent := hl.entries[p.key]
	if ent == nil {
		ent = &winHardlinkEntry{initialLinks: p.nLinks, physBytes: p.physBytes}
		hl.entries[p.key] = ent
	} else {
		if p.nLinks > ent.initialLinks {
			ent.initialLinks = p.nLinks
		}
		if p.physBytes > ent.physBytes {
			ent.physBytes = p.physBytes
		}
	}
	ent.deletedCount++
	if !ent.credited && ent.deletedCount >= ent.initialLinks {
		ent.credited = true
		return ent.physBytes
	}
	return 0
}

// clearReadOnlyByHandleWin 直接在已打开句柄上通过 FileBasicInfo 清除只读属性，零路径 TOCTOU。
func clearReadOnlyByHandleWin(h windows.Handle, attrs uint32) {
	if attrs&fileAttrReadOnly == 0 {
		return
	}
	newAttrs := attrs &^ fileAttrReadOnly
	if newAttrs == 0 {
		newAttrs = windows.FILE_ATTRIBUTE_NORMAL
	}
	bi := diskFileBasicInfo{FileAttributes: newAttrs}
	_ = windows.SetFileInformationByHandle(
		h,
		diskFileBasicInfoClass,
		(*byte)(unsafe.Pointer(&bi)),
		uint32(unsafe.Sizeof(bi)),
	)
}

// fastDeleteOpenedHandleWin 在已打开、已校验非越权的句柄上执行原位删除：
// 优先 Win10 1809+ FileDispositionInfoEx (POSIX_SEMANTICS | IGNORE_READONLY_ATTRIBUTE)，
// 旧系统与非 NTFS 卷在同句柄上清只读位并降级 FileDispositionInfo，全程零路径二次解析（零 TOCTOU）。
func fastDeleteOpenedHandleWin(h windows.Handle, displayPath string, attrs uint32) error {
	ex := diskFileDispositionInfoEx{
		Flags: diskFileDispDelete | diskFileDispPosixSemantics | diskFileDispIgnoreReadonly,
	}
	err := windows.SetFileInformationByHandle(
		h,
		diskFileDispInfoExClass,
		(*byte)(unsafe.Pointer(&ex)),
		uint32(unsafe.Sizeof(ex)),
	)
	if err == nil {
		return nil
	}
	if isWinSharingLockedErr(err) {
		return &os.PathError{Op: "remove", Path: displayPath, Err: err}
	}

	// 同句柄清只读位 + 传统 FileDispositionInfo 平滑降级
	clearReadOnlyByHandleWin(h, attrs)
	legacy := diskFileDispositionInfo{DeleteFile: 1}
	if err2 := windows.SetFileInformationByHandle(
		h,
		diskFileDispInfoClass,
		(*byte)(unsafe.Pointer(&legacy)),
		uint32(unsafe.Sizeof(legacy)),
	); err2 == nil {
		return nil
	} else {
		return &os.PathError{Op: "remove", Path: displayPath, Err: err2}
	}
}

// ntOpenRelativeNoReparse 以已锚定父目录句柄 RootDirectory 相对打开单个直接子项，强制 FILE_OPEN_REPARSE_POINT，
// 从内核层彻底阻断祖先或目标目录被并发替换为 Junction/Symlink 导致的 TOCTOU 越权删除。
func ntOpenRelativeNoReparse(parentHandle windows.Handle, name string, access uint32) (windows.Handle, error) {
	u16, err := windows.UTF16FromString(name)
	if err != nil {
		return windows.InvalidHandle, err
	}
	charLen := len(u16) - 1
	if charLen <= 0 || charLen*2 > 0xFFFF {
		return windows.InvalidHandle, windows.ERROR_INVALID_NAME
	}
	us := windows.NTUnicodeString{
		Length:        uint16(charLen * 2),
		MaximumLength: uint16(len(u16) * 2),
		Buffer:        &u16[0],
	}
	oa := windows.OBJECT_ATTRIBUTES{
		Length:        uint32(unsafe.Sizeof(windows.OBJECT_ATTRIBUTES{})),
		RootDirectory: parentHandle,
		ObjectName:    &us,
		Attributes:    windows.OBJ_CASE_INSENSITIVE,
	}
	var h windows.Handle
	var iosb windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(
		&h,
		access,
		&oa,
		&iosb,
		nil,
		0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		windows.FILE_OPEN,
		windows.FILE_OPEN_REPARSE_POINT|windows.FILE_SYNCHRONOUS_IO_NONALERT,
		0,
		0,
	)
	if err != nil {
		return windows.InvalidHandle, ntErrToWinErr(err)
	}
	return h, nil
}

func openTopTargetHandleWin(longPath string) (windows.Handle, error) {
	u16, err := windows.UTF16PtrFromString(longPath)
	if err != nil {
		return windows.InvalidHandle, err
	}
	const shareAll = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	const openFlags = windows.FILE_FLAG_BACKUP_SEMANTICS | windows.FILE_FLAG_OPEN_REPARSE_POINT

	accessAttempts := []uint32{
		fileListDirectory | windows.DELETE | windows.FILE_READ_ATTRIBUTES | windows.FILE_WRITE_ATTRIBUTES | windows.SYNCHRONIZE,
		fileListDirectory | windows.DELETE | windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE,
		windows.DELETE | windows.FILE_READ_ATTRIBUTES | windows.FILE_WRITE_ATTRIBUTES | windows.SYNCHRONIZE,
		windows.DELETE | windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE,
	}
	var lastErr error
	for _, access := range accessAttempts {
		h, oerr := windows.CreateFile(u16, access, shareAll, nil, windows.OPEN_EXISTING, openFlags, 0)
		if oerr == nil {
			return h, nil
		}
		lastErr = oerr
		if isWinNotExistErr(oerr) {
			return windows.InvalidHandle, oerr
		}
		// 若带 fileListDirectory(0x0001 = 文件上的 FILE_READ_DATA) 时命中共享冲突，仍需尝试去掉该位仅用 DELETE 打开
		if isWinSharingLockedErr(oerr) && access&fileListDirectory == 0 {
			return windows.InvalidHandle, oerr
		}
	}
	return windows.InvalidHandle, lastErr
}

type fastDirNode struct {
	name    string
	parent  *fastDirNode
	handle  windows.Handle
	attrs   uint32
	pending atomic.Int32
	hasErr  atomic.Bool
	closed  atomic.Bool
	started bool
}

func (d *fastDirNode) displayPath() string {
	if d == nil {
		return ""
	}
	if d.parent == nil {
		return d.name
	}
	var parts [32]string
	n := 0
	var overflow []string
	for cur := d; cur != nil; cur = cur.parent {
		if n < len(parts) {
			parts[n] = cur.name
		} else {
			if overflow == nil {
				overflow = append(make([]string, 0, 64), parts[:]...)
			}
			overflow = append(overflow, cur.name)
		}
		n++
	}
	var b strings.Builder
	for i := n - 1; i >= 0; i-- {
		var seg string
		if overflow != nil {
			seg = overflow[i]
		} else {
			seg = parts[i]
		}
		if b.Len() > 0 && !strings.HasSuffix(b.String(), `\`) {
			b.WriteByte('\\')
		}
		b.WriteString(seg)
	}
	return b.String()
}

func (d *fastDirNode) childDisplayPath(childName string) string {
	base := d.displayPath()
	if strings.HasSuffix(base, `\`) {
		return base + childName
	}
	return base + `\` + childName
}

type fastChildEntry struct {
	name         string
	isDirReparse bool
}

type fastFileBatchJob struct {
	parent  *fastDirNode
	entries []fastChildEntry
}

// fastRemovePathWin 句柄锚定高速安全永久删除单个 Windows 文件或目录树：
// 1) 单次 CreateFile(FILE_FLAG_OPEN_REPARSE_POINT) 打开顶层目标句柄并在同句柄上核验 ExpectedIdentity（防排队目标被替换）；
// 2) 重解析点（Symlink/Junction）直接在同句柄删除本体绝不递归，子项全程通过 NtCreateFile(RootDirectory=parentHandle, FILE_OPEN_REPARSE_POINT) 锚定打开，彻底消灭重解析点 TOCTOU；
// 3) 通过 NtQueryDirectoryFile(FileDirectoryInformation) 64KB 流式分批枚举 + 背压有界队列并发删除，杜绝百万单目录内存峰值与枚举错误吞没；
// 4) 通过同句柄 FileStandardInfo / FileCompressionInfo 精确统计真实物理释放空间（硬链接 >1 计 0，稀疏/压缩取真实物理分配量）。
func fastRemovePathWin(
	ctx context.Context,
	cleanPath string,
	expectedID *DeleteTargetIdentity,
	requireIdentity bool,
	workers int,
	tracker *deleteProgressTracker,
	item *deleteItemCounters,
	hl *hardlinkFreedTracker,
) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if hl == nil {
		hl = newHardlinkFreedTracker()
	}
	cleanPath = filepath.Clean(cleanPath)
	longPath := toLongWinPath(cleanPath)

	h, err := openTopTargetHandleWin(longPath)
	if err != nil {
		if isWinNotExistErr(err) {
			if expectedID != nil && expectedID.CaptureErr {
				return &os.PathError{Op: "remove", Path: cleanPath, Err: ErrTargetIdentityMismatch}
			}
			return nil
		}
		return &os.PathError{Op: "remove", Path: cleanPath, Err: err}
	}

	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		_ = windows.CloseHandle(h)
		return &os.PathError{Op: "stat", Path: cleanPath, Err: err}
	}
	if !winIdentityMatchesStrict(info, expectedID, requireIdentity) {
		_ = windows.CloseHandle(h)
		return &os.PathError{Op: "remove", Path: cleanPath, Err: ErrTargetIdentityMismatch}
	}

	isDir := info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
	isReparse := info.FileAttributes&fileAttrReparsePoint != 0
	if !isDir {
		probe := probeHandleFreedInfo(h, info, hl)
		derr := fastDeleteOpenedHandleWin(h, cleanPath, info.FileAttributes)
		_ = windows.CloseHandle(h)
		if derr != nil {
			return derr
		}
		freed := hl.resolveDeletedBytes(probe)
		tracker.recordFile(freed, func() string { return cleanPath }, item)
		return nil
	}
	// 目录符号链接 / NTFS Junction / Mount Point：在已打开句柄上直接删除链接本体，绝不进入递归
	if isReparse {
		derr := fastDeleteOpenedHandleWin(h, cleanPath, info.FileAttributes)
		_ = windows.CloseHandle(h)
		if derr != nil {
			return derr
		}
		tracker.recordDir(func() string { return cleanPath }, item)
		return nil
	}

	return fastRemoveOpenedDirTreeWin(ctx, cleanPath, h, info.FileAttributes, normalizeDeleteWorkers(workers), tracker, item, hl)
}

func fastRemoveOpenedDirTreeWin(
	ctx context.Context,
	rootPath string,
	rootHandle windows.Handle,
	rootAttrs uint32,
	workers int,
	tracker *deleteProgressTracker,
	item *deleteItemCounters,
	hl *hardlinkFreedTracker,
) error {
	if hl == nil {
		hl = newHardlinkFreedTracker()
	}
	root := &fastDirNode{
		name:   rootPath,
		handle: rootHandle,
		attrs:  rootAttrs,
	}
	root.pending.Store(1)

	var (
		mu          sync.Mutex
		cond        = sync.NewCond(&mu)
		dirStack    = make([]*fastDirNode, 0, 256)
		fileBatches = make([]fastFileBatchJob, 0, 64)
		outstanding = int64(1)
		done        bool

		handleMu      sync.Mutex
		openedHandles = map[*fastDirNode]struct{}{root: {}}

		errMu    sync.Mutex
		firstErr error
	)
	dirStack = append(dirStack, root)

	// 兜底释放所有句柄（仅在 wg.Wait() 全部 worker 退出后执行，100% 零句柄泄漏且零 use-after-close）
	closeAllRemainingHandles := func() {
		handleMu.Lock()
		for node := range openedHandles {
			if !node.closed.Swap(true) && node.handle != 0 && node.handle != windows.InvalidHandle {
				_ = windows.CloseHandle(node.handle)
			}
			delete(openedHandles, node)
		}
		handleMu.Unlock()
	}

	registerOpenedHandle := func(node *fastDirNode) {
		handleMu.Lock()
		openedHandles[node] = struct{}{}
		handleMu.Unlock()
	}

	closeNodeHandle := func(node *fastDirNode) {
		if node.closed.Swap(true) {
			return
		}
		handleMu.Lock()
		delete(openedHandles, node)
		handleMu.Unlock()
		if node.handle != 0 && node.handle != windows.InvalidHandle {
			_ = windows.CloseHandle(node.handle)
			node.handle = windows.InvalidHandle
		}
	}

	recordErr := func(err error) {
		if err == nil {
			return
		}
		errMu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		errMu.Unlock()
	}

	if ctx.Done() != nil {
		stopCancelWatch := make(chan struct{})
		watchDone := make(chan struct{})
		go func() {
			defer close(watchDone)
			select {
			case <-ctx.Done():
				mu.Lock()
				done = true
				cond.Broadcast()
				mu.Unlock()
			case <-stopCancelWatch:
			}
		}()
		defer func() {
			close(stopCancelWatch)
			<-watchDone
		}()
	}

	completeDir := func(dir *fastDirNode) {
		for cur := dir; cur != nil; {
			if cur.pending.Add(-1) != 0 {
				return
			}
			parent := cur.parent
			if cur.hasErr.Load() {
				closeNodeHandle(cur)
				if parent != nil {
					parent.hasErr.Store(true)
				}
			} else if ctx.Err() == nil {
				if !cur.closed.Load() && cur.handle != 0 && cur.handle != windows.InvalidHandle {
					if err := fastDeleteOpenedHandleWin(cur.handle, cur.displayPath(), cur.attrs); err != nil {
						recordErr(err)
						if parent != nil {
							parent.hasErr.Store(true)
						}
					} else {
						curRef := cur
						tracker.recordDir(func() string { return curRef.displayPath() }, item)
					}
					closeNodeHandle(cur)
				}
			} else {
				closeNodeHandle(cur)
			}
			cur = parent
		}
	}

	deleteChildEntry := func(parent *fastDirNode, ent fastChildEntry) {
		if ctx.Err() != nil {
			return
		}
		h, err := ntOpenRelativeNoReparse(parent.handle, ent.name, windows.DELETE|windows.FILE_READ_ATTRIBUTES|windows.FILE_WRITE_ATTRIBUTES|windows.SYNCHRONIZE)
		if err != nil && !isWinNotExistErr(err) && !isWinSharingLockedErr(err) {
			h, err = ntOpenRelativeNoReparse(parent.handle, ent.name, windows.DELETE|windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE)
		}
		if err != nil {
			if isWinNotExistErr(err) {
				return
			}
			recordErr(&os.PathError{Op: "remove", Path: parent.childDisplayPath(ent.name), Err: err})
			parent.hasErr.Store(true)
			return
		}
		var info windows.ByHandleFileInformation
		if gerr := windows.GetFileInformationByHandle(h, &info); gerr != nil {
			_ = windows.CloseHandle(h)
			recordErr(&os.PathError{Op: "stat", Path: parent.childDisplayPath(ent.name), Err: gerr})
			parent.hasErr.Store(true)
			return
		}
		isDir := info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
		isRep := info.FileAttributes&fileAttrReparsePoint != 0

		// 普通文件或重解析点均直接通过同句柄原位删；若文件在枚举后被并发换成非空目录则拒绝盲删并返回错误
		var probe handleFreedProbe
		if !isDir {
			probe = probeHandleFreedInfo(h, info, hl)
		}
		derr := fastDeleteOpenedHandleWin(h, parent.childDisplayPath(ent.name), info.FileAttributes)
		_ = windows.CloseHandle(h)
		if derr != nil {
			recordErr(derr)
			parent.hasErr.Store(true)
			return
		}
		if isDir || (isRep && ent.isDirReparse) {
			tracker.recordDir(func() string { return parent.childDisplayPath(ent.name) }, item)
		} else {
			freed := hl.resolveDeletedBytes(probe)
			tracker.recordFile(freed, func() string { return parent.childDisplayPath(ent.name) }, item)
		}
	}

	const fileBatchSize = 32
	maxQueuedFileBatches := workers * 8
	if maxQueuedFileBatches < 24 {
		maxQueuedFileBatches = 24
	}
	maxQueuedDirs := workers * 24
	if maxQueuedDirs < 64 {
		maxQueuedDirs = 64
	}
	if maxQueuedDirs > 256 {
		maxQueuedDirs = 256
	}

	// enumerateOneDir 非递归枚举单个目录，将子目录通过 onSubDirs 交给有界全局队列或本 worker 显式栈就地背压消费。
	enumerateOneDir := func(dir *fastDirNode, dirBuf []byte, utf16Tmp []uint16, single bool, onSubDirs func([]*fastDirNode)) {
		if ctx.Err() != nil {
			return
		}
		// 非根目录在开始枚举时通过父句柄相对打开（强制 FILE_OPEN_REPARSE_POINT），零 TOCTOU！
		if dir.parent != nil && (dir.handle == 0 || dir.handle == windows.InvalidHandle) {
			h, oerr := ntOpenRelativeNoReparse(
				dir.parent.handle,
				dir.name,
				fileListDirectory|windows.DELETE|windows.FILE_READ_ATTRIBUTES|windows.FILE_WRITE_ATTRIBUTES|windows.SYNCHRONIZE,
			)
			if oerr != nil && !isWinNotExistErr(oerr) && !isWinSharingLockedErr(oerr) {
				h, oerr = ntOpenRelativeNoReparse(
					dir.parent.handle,
					dir.name,
					fileListDirectory|windows.DELETE|windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE,
				)
			}
			if oerr != nil {
				if isWinNotExistErr(oerr) {
					dir.closed.Store(true)
					completeDir(dir)
					return
				}
				recordErr(&os.PathError{Op: "open", Path: dir.displayPath(), Err: oerr})
				dir.hasErr.Store(true)
				dir.closed.Store(true)
				completeDir(dir)
				return
			}
			var info windows.ByHandleFileInformation
			if gerr := windows.GetFileInformationByHandle(h, &info); gerr != nil {
				_ = windows.CloseHandle(h)
				recordErr(&os.PathError{Op: "stat", Path: dir.displayPath(), Err: gerr})
				dir.hasErr.Store(true)
				dir.closed.Store(true)
				completeDir(dir)
				return
			}
			isDir := info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
			isRep := info.FileAttributes&fileAttrReparsePoint != 0
			// 若该子项在枚举后被并发替换为 Junction/Symlink 或文件：绝不枚举，直接同句柄删除本体！
			if !isDir || isRep {
				var probe handleFreedProbe
				if !isDir {
					probe = probeHandleFreedInfo(h, info, hl)
				}
				derr := fastDeleteOpenedHandleWin(h, dir.displayPath(), info.FileAttributes)
				_ = windows.CloseHandle(h)
				dir.closed.Store(true)
				if derr != nil {
					recordErr(derr)
					dir.hasErr.Store(true)
				} else if isDir {
					dirRef := dir
					tracker.recordDir(func() string { return dirRef.displayPath() }, item)
				} else {
					dirRef := dir
					freed := hl.resolveDeletedBytes(probe)
					tracker.recordFile(freed, func() string { return dirRef.displayPath() }, item)
				}
				completeDir(dir)
				return
			}
			dir.handle = h
			dir.attrs = info.FileAttributes
			registerOpenedHandle(dir)
		}

		// 在已锚定且验明非重解析点的目录句柄上调用 NtQueryDirectoryFile 流式枚举
		localBatch := make([]fastChildEntry, 0, fileBatchSize)
		flushBatch := func(allowInlineBackpressure bool) {
			if len(localBatch) == 0 || ctx.Err() != nil {
				return
			}
			enqueued := false
			if !allowInlineBackpressure {
				for _, ent := range localBatch {
					deleteChildEntry(dir, ent)
					if ctx.Err() != nil {
						break
					}
				}
				localBatch = localBatch[:0]
				return
			}
			mu.Lock()
			if !done && ctx.Err() == nil && len(fileBatches) < maxQueuedFileBatches {
				batchCopy := make([]fastChildEntry, len(localBatch))
				copy(batchCopy, localBatch)
				dir.pending.Add(1)
				fileBatches = append(fileBatches, fastFileBatchJob{parent: dir, entries: batchCopy})
				outstanding++
				cond.Signal()
				enqueued = true
			}
			mu.Unlock()
			if enqueued {
				localBatch = localBatch[:0]
				return
			}
			// 队列已达有界上限（背压）：当前 worker 直接就地消费，将内存峰值死锁在恒定低水位
			for _, ent := range localBatch {
				deleteChildEntry(dir, ent)
				if ctx.Err() != nil {
					break
				}
			}
			localBatch = localBatch[:0]
		}

		restart := !dir.started
		dir.started = true
		for {
			if ctx.Err() != nil {
				return
			}
			limit, qdone, qerr := queryDirEntriesWin(dir.handle, dirBuf, restart, single)
			restart = false
			if qerr != nil {
				// 显式捕获真实目录枚举 I/O 错误，绝不静默当成正常结束
				recordErr(&os.PathError{Op: "readdir", Path: dir.displayPath(), Err: qerr})
				dir.hasErr.Store(true)
				break
			}
			if qdone {
				break
			}

			var chunkSubDirs []*fastDirNode
			off := 0
			for off+64 <= limit {
				if ctx.Err() != nil {
					return
				}
				nextOff := int(binary.LittleEndian.Uint32(dirBuf[off : off+4]))
				attrs := binary.LittleEndian.Uint32(dirBuf[off+56 : off+60])
				nameBytes := int(binary.LittleEndian.Uint32(dirBuf[off+60 : off+64]))
				if nameBytes > 0 && off+64+nameBytes <= limit {
					u16Len := nameBytes / 2
					var name string
					if u16Len <= len(utf16Tmp) {
						for k := 0; k < u16Len; k++ {
							utf16Tmp[k] = binary.LittleEndian.Uint16(dirBuf[off+64+k*2 : off+66+k*2])
						}
						name = windows.UTF16ToString(utf16Tmp[:u16Len])
					} else {
						dyn := make([]uint16, u16Len)
						for k := 0; k < u16Len; k++ {
							dyn[k] = binary.LittleEndian.Uint16(dirBuf[off+64+k*2 : off+66+k*2])
						}
						name = windows.UTF16ToString(dyn)
					}
					if name != "." && name != ".." && name != "" {
						isSubDir := attrs&windows.FILE_ATTRIBUTE_DIRECTORY != 0
						isRep := attrs&fileAttrReparsePoint != 0
						if isSubDir && !isRep {
							child := &fastDirNode{
								name:   name,
								parent: dir,
							}
							child.pending.Store(1)
							chunkSubDirs = append(chunkSubDirs, child)
						} else {
							localBatch = append(localBatch, fastChildEntry{
								name:         name,
								isDirReparse: isSubDir && isRep,
							})
							if len(localBatch) >= fileBatchSize {
								flushBatch(true)
							}
						}
					}
				}
				if nextOff == 0 {
					break
				}
				off += nextOff
			}

			if len(chunkSubDirs) > 0 && ctx.Err() == nil {
				if single {
					flushBatch(false)
				}
				onSubDirs(chunkSubDirs)
				if single {
					return
				}
			}
		}

		if ctx.Err() != nil {
			return
		}
		// 剩余不足一批的条目由当前 worker 直接就地清理
		flushBatch(false)
		completeDir(dir)
	}

	// A full queue switches this worker to one-entry directory reads. Resume
	// each parent using its open handle's cursor rather than buffering siblings.
	enumerateDir := func(rootDir *fastDirNode, dirBuf, inlineBuf []byte, utf16Tmp []uint16) {
		enumerateOneDir(rootDir, dirBuf, utf16Tmp, false, func(subs []*fastDirNode) {
			if ctx.Err() != nil {
				return
			}
			rootDir.pending.Add(int32(len(subs)))
			mu.Lock()
			room := min(maxQueuedDirs-len(dirStack), len(subs))
			if room > 0 {
				dirStack = append(dirStack, subs[:room]...)
				outstanding += int64(room)
				cond.Broadcast()
			}
			mu.Unlock()
			for _, sub := range subs[room:] {
				for cur := sub; cur != rootDir; {
					if ctx.Err() != nil {
						return
					}
					next := cur.parent
					enumerateOneDir(cur, inlineBuf, utf16Tmp, true, func(children []*fastDirNode) {
						cur.pending.Add(1)
						next = children[0]
					})
					cur = next
				}
			}
		})
	}

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dirBuf := make([]byte, 64*1024)
			inlineBuf := make([]byte, 16*1024)
			var utf16Tmp [260]uint16
			for {
				mu.Lock()
				for len(fileBatches) == 0 && len(dirStack) == 0 {
					if done || outstanding <= 0 || ctx.Err() != nil {
						done = true
						cond.Broadcast()
						mu.Unlock()
						return
					}
					cond.Wait()
				}
				if done || ctx.Err() != nil {
					mu.Unlock()
					return
				}
				var (
					hasBatch bool
					batch    fastFileBatchJob
					dir      *fastDirNode
				)
				if len(fileBatches) > 0 {
					last := len(fileBatches) - 1
					batch = fileBatches[last]
					fileBatches[last] = fastFileBatchJob{}
					fileBatches = fileBatches[:last]
					hasBatch = true
				} else {
					last := len(dirStack) - 1
					dir = dirStack[last]
					dirStack[last] = nil
					dirStack = dirStack[:last]
				}
				mu.Unlock()

				if hasBatch {
					for _, ent := range batch.entries {
						if ctx.Err() != nil {
							break
						}
						deleteChildEntry(batch.parent, ent)
					}
					if ctx.Err() == nil {
						completeDir(batch.parent)
					}
				} else {
					enumerateDir(dir, dirBuf, inlineBuf, utf16Tmp[:])
				}

				mu.Lock()
				outstanding--
				if outstanding <= 0 {
					done = true
					cond.Broadcast()
				}
				mu.Unlock()
			}
		}()
	}

	wg.Wait()
	closeAllRemainingHandles()
	if err := ctx.Err(); err != nil {
		return err
	}
	return firstErr
}

func queryDirEntriesChunkWin(handle windows.Handle, buf []byte, restart bool) (int, bool, error) {
	return queryDirEntriesWin(handle, buf, restart, false)
}

func queryDirEntriesWin(handle windows.Handle, buf []byte, restart, single bool) (int, bool, error) {
	var one uintptr
	if single {
		one = 1
	}
	if len(buf) == 0 {
		return 0, true, nil
	}
	var restartFlag uintptr
	if restart {
		restartFlag = 1
	}
	var iosb ioStatusBlock
	st, _, _ := procNtQueryDirectoryFile.Call(
		uintptr(handle),
		0, 0, 0,
		uintptr(unsafe.Pointer(&iosb)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
		fileDirectoryInfoClass,
		one,
		0, // FileName = NULL
		restartFlag,
	)
	status := uint32(st)
	if status == statusNoMoreFiles || status == statusNoSuchFile {
		return 0, true, nil
	}
	if int32(status) < 0 {
		return 0, false, windows.NTStatus(status).Errno()
	}
	limit := int(iosb.Info)
	if limit <= 0 {
		return 0, true, nil
	}
	if limit > len(buf) {
		limit = len(buf)
	}
	return limit, false, nil
}
