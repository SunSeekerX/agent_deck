package updater

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"io"

	"github.com/klauspost/compress/zstd"
)

// 二进制差分补丁采用 Colin Percival bsdiff 算法 + Zstd 独立三流压缩：
//
//	blocksCount(uvarint), ctrlLen(uvarint), diffLen(uvarint),
//	zstd(ctrl), zstd(diff), zstd(extra)
//
// 相比传统 bzip2/deflate，Zstd 对 Go 二进制搬移后的零字节差分流压缩率更高且客户端解压快 3-5 倍。

const bsdiffMaxMatch = 64 << 10

var errDamagedPatch = errors.New("damaged binary patch")

// BinaryDiff 计算将 old 转为 target 的压缩二进制补丁。
func BinaryDiff(old, target []byte) ([]byte, error) {
	sa := buildSuffixArray(old)
	type block struct {
		diff, extra int
		seek        int
	}
	var blocks []block
	var diff, extra []byte
	var scan, pos, length int
	var lastScan, lastPos, lastOffset int

	for scan < len(target) {
		oldScore := 0
		scan += length
		for scsc := scan; scan < len(target); scan++ {
			length, pos = searchSuffix(sa, old, target[scan:])
			for ; scsc < scan+length; scsc++ {
				if scsc+lastOffset < len(old) && old[scsc+lastOffset] == target[scsc] {
					oldScore++
				}
			}
			if (length == oldScore && length != 0) || length > oldScore+8 {
				break
			}
			if scan+lastOffset < len(old) && old[scan+lastOffset] == target[scan] {
				oldScore--
			}
		}
		if length == oldScore && scan != len(target) {
			continue
		}

		lenF := 0
		for i, s, best := 0, 0, 0; lastScan+i < scan && lastPos+i < len(old); {
			if old[lastPos+i] == target[lastScan+i] {
				s++
			}
			i++
			if s*2-i > best*2-lenF {
				best, lenF = s, i
			}
		}
		lenB := 0
		if scan < len(target) {
			for i, s, best := 1, 0, 0; scan >= lastScan+i && pos >= i; i++ {
				if old[pos-i] == target[scan-i] {
					s++
				}
				if s*2-i > best*2-lenB {
					best, lenB = s, i
				}
			}
		}
		if overlap := lastScan + lenF - (scan - lenB); overlap > 0 {
			s, best, lenS := 0, 0, 0
			for i := 0; i < overlap; i++ {
				if target[lastScan+lenF-overlap+i] == old[lastPos+lenF-overlap+i] {
					s++
				}
				if target[scan-lenB+i] == old[pos-lenB+i] {
					s--
				}
				if s > best {
					best, lenS = s, i+1
				}
			}
			lenF += lenS - overlap
			lenB -= lenS
		}

		for i := 0; i < lenF; i++ {
			diff = append(diff, target[lastScan+i]-old[lastPos+i])
		}
		extra = append(extra, target[lastScan+lenF:scan-lenB]...)
		b := block{
			diff:  lenF,
			extra: scan - lenB - (lastScan + lenF),
			seek:  pos - lenB - (lastPos + lenF),
		}
		if b.diff == 0 && b.extra == 0 && len(blocks) > 0 {
			blocks[len(blocks)-1].seek += b.seek
		} else {
			blocks = append(blocks, b)
		}
		lastScan, lastPos, lastOffset = scan-lenB, pos-lenB, pos-scan
	}

	var ctrl []byte
	for _, b := range blocks {
		ctrl = binary.AppendUvarint(ctrl, uint64(b.diff))
		ctrl = binary.AppendUvarint(ctrl, uint64(b.extra))
		ctrl = binary.AppendVarint(ctrl, int64(b.seek))
	}

	enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedBetterCompression))
	if err != nil {
		return nil, err
	}
	defer enc.Close()

	ctrlZ := enc.EncodeAll(ctrl, nil)
	diffZ := enc.EncodeAll(diff, nil)
	extraZ := enc.EncodeAll(extra, nil)

	head := binary.AppendUvarint(nil, uint64(len(blocks)))
	head = binary.AppendUvarint(head, uint64(len(ctrlZ)))
	head = binary.AppendUvarint(head, uint64(len(diffZ)))

	out := make([]byte, 0, len(head)+len(ctrlZ)+len(diffZ)+len(extraZ))
	out = append(out, head...)
	out = append(out, ctrlZ...)
	out = append(out, diffZ...)
	out = append(out, extraZ...)
	return out, nil
}

// BinaryPatch 流式将补丁应用到 old 并把还原的目标字节写入 w（严格限制输出不超过 size 字节）。
func BinaryPatch(w io.Writer, size int64, old io.ReaderAt, oldSize int64, patch io.ReaderAt, patchSize int64) error {
	var head [3 * binary.MaxVarintLen64]byte
	n, _ := patch.ReadAt(head[:min(patchSize, int64(len(head)))], 0)
	var blocks, ctrlLen, diffLen uint64
	start, ok := readUvarints(head[:n], &blocks, &ctrlLen, &diffLen)
	if !ok || size < 0 || blocks > uint64(size)+1 ||
		ctrlLen > uint64(patchSize-start) || diffLen > uint64(patchSize-start)-ctrlLen {
		return errDamagedPatch
	}
	extraStart := start + int64(ctrlLen) + int64(diffLen)

	ctrlDec, err := zstd.NewReader(io.NewSectionReader(patch, start, int64(ctrlLen)))
	if err != nil {
		return errDamagedPatch
	}
	defer ctrlDec.Close()
	diffDec, err := zstd.NewReader(io.NewSectionReader(patch, start+int64(ctrlLen), int64(diffLen)))
	if err != nil {
		return errDamagedPatch
	}
	defer diffDec.Close()
	extraDec, err := zstd.NewReader(io.NewSectionReader(patch, extraStart, patchSize-extraStart))
	if err != nil {
		return errDamagedPatch
	}
	defer extraDec.Close()

	ctrl := bufio.NewReader(ctrlDec)
	buf := make([]byte, 32<<10)
	oldBuf := make([]byte, len(buf))
	var oldPos, left int64 = 0, size

	for i := uint64(0); i < blocks; i++ {
		d, err1 := binary.ReadUvarint(ctrl)
		e, err2 := binary.ReadUvarint(ctrl)
		seek, err3 := binary.ReadVarint(ctrl)
		if err1 != nil || err2 != nil || err3 != nil || d > uint64(left) || e > uint64(left)-d {
			return errDamagedPatch
		}
		left -= int64(d + e)
		for d > 0 {
			chunk := int(min(d, uint64(len(buf))))
			if _, err := io.ReadFull(diffDec, buf[:chunk]); err != nil {
				return errDamagedPatch
			}
			clear(oldBuf[:chunk])
			if from, to := max(oldPos, 0), min(oldPos+int64(chunk), oldSize); from < to {
				if _, err := old.ReadAt(oldBuf[from-oldPos:to-oldPos], from); err != nil {
					return err
				}
			}
			for j := 0; j < chunk; j++ {
				buf[j] += oldBuf[j]
			}
			if _, err := w.Write(buf[:chunk]); err != nil {
				return err
			}
			oldPos += int64(chunk)
			d -= uint64(chunk)
		}
		if copied, err := io.CopyN(w, extraDec, int64(e)); copied != int64(e) {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				return errDamagedPatch
			}
			return err
		}
		oldPos += seek
		if oldPos < -(1<<40) || oldPos > 1<<40 {
			return errDamagedPatch
		}
	}
	if left != 0 {
		return errDamagedPatch
	}
	return nil
}

func searchSuffix(sa []int32, old, b []byte) (length, pos int) {
	b = b[:min(len(b), bsdiffMaxMatch)]
	lo, hi := 0, len(sa)-1
	for hi-lo >= 2 {
		mid := lo + (hi-lo)/2
		if bytes.Compare(old[sa[mid]:], b) < 0 {
			lo = mid
		} else {
			hi = mid
		}
	}
	x, y := commonPrefixLen(old[sa[lo]:], b), commonPrefixLen(old[sa[hi]:], b)
	if x > y {
		return x, int(sa[lo])
	}
	return y, int(sa[hi])
}

func commonPrefixLen(a, b []byte) int {
	n := min(len(a), len(b))
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}

func readUvarints(b []byte, vs ...*uint64) (int64, bool) {
	n := 0
	for _, v := range vs {
		x, k := binary.Uvarint(b[n:])
		if k <= 0 {
			return 0, false
		}
		*v, n = x, n+k
	}
	return int64(n), true
}

// buildSuffixArray 使用 Larsson-Sadakane qsufsort 构造后缀数组（O(N log N)，零额外指针堆分配）。
func buildSuffixArray(b []byte) []int32 {
	n := int32(len(b))
	I := make([]int32, n+1)
	V := make([]int32, n+1)
	var buckets [256]int32
	for _, c := range b {
		buckets[c]++
	}
	for i := 1; i < 256; i++ {
		buckets[i] += buckets[i-1]
	}
	for i := 255; i > 0; i-- {
		buckets[i] = buckets[i-1]
	}
	buckets[0] = 0
	for i, c := range b {
		buckets[c]++
		I[buckets[c]] = int32(i)
	}
	I[0] = n
	for i, c := range b {
		V[i] = buckets[c]
	}
	V[n] = 0
	for i := 1; i < 256; i++ {
		if buckets[i] == buckets[i-1]+1 {
			I[buckets[i]] = -1
		}
	}
	I[0] = -1

	for h := int32(1); I[0] != -(n + 1); h += h {
		var run int32
		i := int32(0)
		for i < n+1 {
			if I[i] < 0 {
				run -= I[i]
				i -= I[i]
				continue
			}
			if run != 0 {
				I[i-run] = -run
			}
			size := V[I[i]] + 1 - i
			qsufSplit(I, V, i, size, h)
			i += size
			run = 0
		}
		if run != 0 {
			I[i-run] = -run
		}
	}
	for i := int32(0); i < n+1; i++ {
		I[V[i]] = i
	}
	return I
}

func qsufSplit(I, V []int32, start, size, h int32) {
	for size >= 16 {
		x := V[I[start+size/2]+h]
		var jj, kk int32
		for i := start; i < start+size; i++ {
			switch v := V[I[i]+h]; {
			case v < x:
				jj++
			case v == x:
				kk++
			}
		}
		jj += start
		kk += jj
		i, j, k := start, int32(0), int32(0)
		for i < jj {
			switch v := V[I[i]+h]; {
			case v < x:
				i++
			case v == x:
				I[i], I[jj+j] = I[jj+j], I[i]
				j++
			default:
				I[i], I[kk+k] = I[kk+k], I[i]
				k++
			}
		}
		for jj+j < kk {
			if V[I[jj+j]+h] == x {
				j++
			} else {
				I[jj+j], I[kk+k] = I[kk+k], I[jj+j]
				k++
			}
		}
		if jj > start {
			qsufSplit(I, V, start, jj-start, h)
		}
		for m := int32(0); m < kk-jj; m++ {
			V[I[jj+m]] = kk - 1
		}
		if jj == kk-1 {
			I[jj] = -1
		}
		size = start + size - kk
		start = kk
	}
	if size <= 0 {
		return
	}
	for k, j := start, int32(0); k < start+size; k += j {
		j = 1
		x := V[I[k]+h]
		for i := int32(1); k+i < start+size; i++ {
			v := V[I[k+i]+h]
			if v < x {
				x = v
				j = 0
			}
			if v == x {
				I[k+j], I[k+i] = I[k+i], I[k+j]
				j++
			}
		}
		for m := int32(0); m < j; m++ {
			V[I[k+m]] = k + j - 1
		}
		if j == 1 {
			I[k] = -1
		}
	}
}
