package disklens

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"unsafe"
)

// 紧凑二进制流协议（供 Windows 提权 MFT Helper Named Pipe 与 WSL 静态 Linux Helper stdout 复用）
const (
	wireMagic = "ADDS"
	wireVer   = uint8(2)

	wireFrameProgress  uint8 = 1 // files(u64) + dirs(u64) + bytes(i64) + percent_x10000(u32)
	wireFrameNode      uint8 = 2 // 流式逐批节点（供 WSL Helper 实时流式推送）
	wireFrameVolume    uint8 = 3 // totalBytes(i64) + freeBytes(i64) + skippedDirs(u32)
	wireFrameError     uint8 = 4 // utf8 error string
	wireFrameDone      uint8 = 5 // elapsedMs(i64)
	wireFrameArenaBulk uint8 = 6 // 零序列化整块 Arena 传输（已 Finalize 的 []Node + NameBuf，供本地同机 MFT IPC 极速直传）
	wireFrameHardlinks uint8 = 7 // 硬链接组元数据（用于删除主链接时准确转移物理占用）
	wireFrameFileLinks uint8 = 8 // device(u64), file(u64), count(u32), wire node IDs
)

// WireWriter 将扫描进度与节点批次高吞吐写入流
type WireWriter struct {
	bw  *bufio.Writer
	buf []byte
}

// NewWireWriter 创建并立即写入协议魔数与版本号
func NewWireWriter(w io.Writer) (*WireWriter, error) {
	bw := bufio.NewWriterSize(w, 1024*1024)
	if _, err := bw.WriteString(wireMagic); err != nil {
		return nil, err
	}
	if err := bw.WriteByte(wireVer); err != nil {
		return nil, err
	}
	return &WireWriter{
		bw:  bw,
		buf: make([]byte, 0, 128*1024),
	}, nil
}

func (ww *WireWriter) writeFrame(frameType uint8, payload []byte) error {
	var hdr [5]byte
	hdr[0] = frameType
	binary.LittleEndian.PutUint32(hdr[1:5], uint32(len(payload)))
	if _, err := ww.bw.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := ww.bw.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

// WriteProgress 发送实时进度帧并刷新缓冲
func (ww *WireWriter) WriteProgress(files, dirs uint64, bytes int64, pct float32) error {
	var p [28]byte
	binary.LittleEndian.PutUint64(p[0:8], files)
	binary.LittleEndian.PutUint64(p[8:16], dirs)
	binary.LittleEndian.PutUint64(p[16:24], uint64(bytes))
	if pct < 0 {
		pct = 0
	}
	if pct > 1 {
		pct = 1
	}
	binary.LittleEndian.PutUint32(p[24:28], uint32(pct*10000))
	if err := ww.writeFrame(wireFrameProgress, p[:]); err != nil {
		return err
	}
	return ww.bw.Flush()
}

// WriteVolume 发送卷容量与跳过目录计数帧
func (ww *WireWriter) WriteVolume(totalBytes, freeBytes int64, skippedDirs uint32) error {
	return ww.WriteVolumeUsage(totalBytes, totalBytes-freeBytes, freeBytes, skippedDirs)
}

func (ww *WireWriter) WriteVolumeUsage(totalBytes, usedBytes, availableBytes int64, skippedDirs uint32) error {
	var p [28]byte
	binary.LittleEndian.PutUint64(p[0:8], uint64(totalBytes))
	binary.LittleEndian.PutUint64(p[8:16], uint64(availableBytes))
	binary.LittleEndian.PutUint32(p[16:20], skippedDirs)
	binary.LittleEndian.PutUint64(p[20:28], uint64(usedBytes))
	return ww.writeFrame(wireFrameVolume, p[:])
}

// WriteError 发送错误帧并刷新
func (ww *WireWriter) WriteError(msg string) error {
	if err := ww.writeFrame(wireFrameError, []byte(msg)); err != nil {
		return err
	}
	return ww.bw.Flush()
}

// WriteDone 发送完成帧并刷新
func (ww *WireWriter) WriteDone(elapsedMs int64) error {
	var p [8]byte
	binary.LittleEndian.PutUint64(p[0:8], uint64(elapsedMs))
	if err := ww.writeFrame(wireFrameDone, p[:]); err != nil {
		return err
	}
	return ww.bw.Flush()
}

// WriteTreeBulk 以零序列化整块二进制方式直接写出已 Finalize 的 Nodes 与 NameBuf（300 万节点仅需 ~50ms，接收端零反序列化与零重复 Finalize）
func (ww *WireWriter) WriteTreeBulk(tree *ScanTree) error {
	if tree == nil || len(tree.Nodes) == 0 {
		return nil
	}
	nodeCount := uint32(len(tree.Nodes))
	nodeSize := uint32(unsafe.Sizeof(Node{}))
	nameBytes := uint64(len(tree.NameBuf))

	var meta [21]byte
	meta[0] = wireFrameArenaBulk
	binary.LittleEndian.PutUint32(meta[1:5], 16) // header meta payload len
	binary.LittleEndian.PutUint32(meta[5:9], nodeCount)
	binary.LittleEndian.PutUint32(meta[9:13], nodeSize)
	binary.LittleEndian.PutUint64(meta[13:21], nameBytes)
	if _, err := ww.bw.Write(meta[:]); err != nil {
		return err
	}

	rawNodes := unsafe.Slice((*byte)(unsafe.Pointer(&tree.Nodes[0])), int(nodeCount)*int(nodeSize))
	if _, err := ww.bw.Write(rawNodes); err != nil {
		return err
	}
	if len(tree.NameBuf) > 0 {
		if _, err := ww.bw.Write(tree.NameBuf); err != nil {
			return err
		}
	}
	return ww.writeFileLinks(tree)
}

func (ww *WireWriter) writeFileLinks(tree *ScanTree) error {
	seen := make(map[uint32]bool, len(tree.HardlinkKeys))
	ww.buf = ww.buf[:0]
	for _, group := range tree.HardlinkGroups {
		if len(group) == 0 || seen[group[0]] {
			continue
		}
		seen[group[0]] = true
		key := tree.HardlinkKeys[group[0]]
		ww.buf = binary.LittleEndian.AppendUint64(ww.buf, key.Device)
		ww.buf = binary.LittleEndian.AppendUint64(ww.buf, key.File)
		ww.buf = binary.LittleEndian.AppendUint32(ww.buf, uint32(len(group)))
		for _, id := range group {
			ww.buf = binary.LittleEndian.AppendUint32(ww.buf, id)
		}
		if len(ww.buf) >= 256*1024 {
			if err := ww.writeFrame(wireFrameFileLinks, ww.buf); err != nil {
				return err
			}
			ww.buf = ww.buf[:0]
		}
	}
	if len(ww.buf) > 0 {
		return ww.writeFrame(wireFrameFileLinks, ww.buf)
	}
	return nil
}

// WriteTree 将 ScanTree 按标准可移植节点帧分批写入流
func (ww *WireWriter) WriteTree(tree *ScanTree) error {
	const batchLimit = 4096
	n := uint32(len(tree.Nodes))
	if n <= 1 {
		return nil
	}
	for start := uint32(1); start < n; start += batchLimit {
		end := start + batchLimit
		if end > n {
			end = n
		}
		count := end - start
		ww.buf = ww.buf[:0]
		ww.buf = binary.LittleEndian.AppendUint32(ww.buf, count)
		for i := start; i < end; i++ {
			nd := tree.Nodes[i]
			name := tree.NodeNameBytes(i)
			if len(name) > 0xFFFF {
				name = name[:0xFFFF]
			}
			ww.buf = binary.LittleEndian.AppendUint32(ww.buf, i)
			ww.buf = binary.LittleEndian.AppendUint32(ww.buf, nd.Parent)
			ww.buf = binary.LittleEndian.AppendUint16(ww.buf, nd.Flags)
			ww.buf = binary.LittleEndian.AppendUint64(ww.buf, uint64(nd.ModTime))
			ww.buf = binary.LittleEndian.AppendUint64(ww.buf, uint64(nd.LogicalSize))
			ww.buf = binary.LittleEndian.AppendUint64(ww.buf, uint64(nd.AllocSize))
			ww.buf = binary.LittleEndian.AppendUint16(ww.buf, uint16(len(name)))
			ww.buf = append(ww.buf, name...)
		}
		if err := ww.writeFrame(wireFrameNode, ww.buf); err != nil {
			return err
		}
	}
	return ww.writeFileLinks(tree)
}

// ReadWireStream 从流中解码扫描树并实时触发进度回调；bulkLoaded 为 true 表示节点已完成 Finalize 排序无需二次汇总
func ReadWireStream(r io.Reader, target ScanTarget, engine ScanEngine, onProgress func(ScanProgress)) (tree *ScanTree, volTotal int64, volFree int64, err error) {
	tree, volTotal, volFree, _, err = readWireStreamEx(r, target, engine, onProgress)
	return tree, volTotal, volFree, err
}

func readWireStreamEx(r io.Reader, target ScanTarget, engine ScanEngine, onProgress func(ScanProgress)) (tree *ScanTree, volTotal int64, volFree int64, bulkFinalized bool, err error) {
	br := bufio.NewReaderSize(r, 1024*1024)
	var magic [5]byte
	if _, err := io.ReadFull(br, magic[:]); err != nil {
		return nil, 0, 0, false, fmt.Errorf("read scanner stream header: %w", err)
	}
	if string(magic[:4]) != wireMagic || magic[4] != wireVer {
		return nil, 0, 0, false, fmt.Errorf("invalid scanner stream header: %x", magic)
	}

	tree = NewScanTree(target, engine, 65536)
	idToIdx := make([]uint32, 1, 65536)
	idToIdx[0] = 0

	var (
		payload []byte
		hdr     [5]byte
		gotDone bool
	)

	for {
		if _, err := io.ReadFull(br, hdr[:]); err != nil {
			if errors.Is(err, io.EOF) && gotDone {
				break
			}
			return nil, 0, 0, false, fmt.Errorf("read frame header: %w", err)
		}
		fType := hdr[0]
		fLen := int(binary.LittleEndian.Uint32(hdr[1:5]))
		if fLen > 64*1024*1024 {
			return nil, 0, 0, false, fmt.Errorf("scanner frame too large: %d", fLen)
		}
		if cap(payload) < fLen {
			payload = make([]byte, fLen)
		} else {
			payload = payload[:fLen]
		}
		if fLen > 0 {
			if _, err := io.ReadFull(br, payload); err != nil {
				return nil, 0, 0, false, fmt.Errorf("read frame body: %w", err)
			}
		}

		switch fType {
		case wireFrameProgress:
			if len(payload) >= 28 && onProgress != nil {
				files := binary.LittleEndian.Uint64(payload[0:8])
				dirs := binary.LittleEndian.Uint64(payload[8:16])
				bytes := int64(binary.LittleEndian.Uint64(payload[16:24]))
				pct := float32(binary.LittleEndian.Uint32(payload[24:28])) / 10000.0
				onProgress(ScanProgress{
					Engine:       engine,
					FilesScanned: files,
					DirsScanned:  dirs,
					BytesScanned: bytes,
					Percent:      pct,
				})
			}
		case wireFrameVolume:
			if len(payload) >= 28 {
				volTotal = int64(binary.LittleEndian.Uint64(payload[0:8]))
				volFree = int64(binary.LittleEndian.Uint64(payload[8:16]))
				tree.SkippedDirs = binary.LittleEndian.Uint32(payload[16:20])
				tree.Target.TotalBytes = volTotal
				tree.Target.FreeBytes = volFree
				tree.Target.UsedBytes = int64(binary.LittleEndian.Uint64(payload[20:28]))
			}
		case wireFrameArenaBulk:
			if len(payload) < 16 {
				return nil, 0, 0, false, errors.New("corrupt bulk arena header")
			}
			nodeCount := binary.LittleEndian.Uint32(payload[0:4])
			nodeSize := binary.LittleEndian.Uint32(payload[4:8])
			nameBytes := binary.LittleEndian.Uint64(payload[8:16])
			if nodeSize != uint32(unsafe.Sizeof(Node{})) {
				return nil, 0, 0, false, fmt.Errorf("bulk node size mismatch: %d", nodeSize)
			}
			if nodeCount > 50_000_000 || nameBytes > 2*1024*1024*1024 {
				return nil, 0, 0, false, errors.New("bulk arena exceeds safety limit")
			}
			nodes := make([]Node, nodeCount)
			if nodeCount > 0 {
				rawNodes := unsafe.Slice((*byte)(unsafe.Pointer(&nodes[0])), int(nodeCount)*int(nodeSize))
				if _, err := io.ReadFull(br, rawNodes); err != nil {
					return nil, 0, 0, false, fmt.Errorf("read bulk nodes: %w", err)
				}
			}
			names := make([]byte, nameBytes)
			if nameBytes > 0 {
				if _, err := io.ReadFull(br, names); err != nil {
					return nil, 0, 0, false, fmt.Errorf("read bulk names: %w", err)
				}
			}
			tree.Nodes = nodes
			tree.NameBuf = names
			tree.TopFiles = tree.ComputeTopFiles(200)
			bulkFinalized = true
		case wireFrameFileLinks:
			for off := 0; off < len(payload); {
				if off+20 > len(payload) {
					return nil, 0, 0, false, errors.New("truncated file link group")
				}
				key := FileIdentity{Device: binary.LittleEndian.Uint64(payload[off:]), File: binary.LittleEndian.Uint64(payload[off+8:])}
				count := uint64(binary.LittleEndian.Uint32(payload[off+16:]))
				off += 20
				if count == 0 || count*4 > uint64(len(payload)-off) {
					return nil, 0, 0, false, errors.New("invalid file link count")
				}
				group := make([]uint32, int(count))
				for i := range group {
					id := binary.LittleEndian.Uint32(payload[off:])
					off += 4
					if !bulkFinalized {
						if int(id) >= len(idToIdx) {
							return nil, 0, 0, false, errors.New("unknown file link ID")
						}
						id = idToIdx[id]
					}
					if id == 0 || int(id) >= len(tree.Nodes) || tree.Nodes[id].IsDir() {
						return nil, 0, 0, false, errors.New("invalid file link node")
					}
					group[i] = id
				}
				tree.RegisterFileLinks(group, key)
			}

		case wireFrameHardlinks:
			off := 0
			for off+4 <= len(payload) {
				cnt := int(binary.LittleEndian.Uint32(payload[off : off+4]))
				off += 4
				if cnt < 2 || off+cnt*4 > len(payload) {
					break
				}
				grp := make([]uint32, cnt)
				for k := 0; k < cnt; k++ {
					grp[k] = binary.LittleEndian.Uint32(payload[off : off+4])
					off += 4
				}
				tree.RegisterHardlinkGroup(grp)
			}
		case wireFrameNode:
			if len(payload) < 4 {
				continue
			}
			cnt := int(binary.LittleEndian.Uint32(payload[0:4]))
			off := 4
			for i := 0; i < cnt && off+36 <= len(payload); i++ {
				wireID := binary.LittleEndian.Uint32(payload[off : off+4])
				wireParent := binary.LittleEndian.Uint32(payload[off+4 : off+8])
				flags := binary.LittleEndian.Uint16(payload[off+8 : off+10])
				modTime := int64(binary.LittleEndian.Uint64(payload[off+10 : off+18]))
				logic := int64(binary.LittleEndian.Uint64(payload[off+18 : off+26]))
				alloc := int64(binary.LittleEndian.Uint64(payload[off+26 : off+34]))
				nameLen := int(binary.LittleEndian.Uint16(payload[off+34 : off+36]))
				off += 36
				if off+nameLen > len(payload) {
					break
				}
				nameBytes := payload[off : off+nameLen]
				off += nameLen

				parentIdx := uint32(0)
				if int(wireParent) < len(idToIdx) {
					parentIdx = idToIdx[wireParent]
				}
				idx := tree.AddChildBytes(parentIdx, nameBytes, flags, modTime, logic, alloc)
				if int(wireID) >= len(idToIdx) {
					need := int(wireID) + 1
					if need <= cap(idToIdx) {
						idToIdx = idToIdx[:need]
					} else {
						newCap := cap(idToIdx) * 2
						if newCap < need {
							newCap = need + 65536
						}
						grow := make([]uint32, need, newCap)
						copy(grow, idToIdx)
						idToIdx = grow
					}
				}
				idToIdx[wireID] = idx
			}
		case wireFrameError:
			return nil, 0, 0, false, errors.New(string(payload))
		case wireFrameDone:
			if len(payload) >= 8 {
				tree.ElapsedMs = int64(binary.LittleEndian.Uint64(payload[0:8]))
			}
			gotDone = true
		}
		if gotDone {
			break
		}
	}
	return tree, volTotal, volFree, bulkFinalized, nil
}
