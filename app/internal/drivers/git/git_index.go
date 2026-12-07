package gitops

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"math/bits"
	"path/filepath"
	"strings"
)

func loadGitIndexTrackedPaths(indexPath string, hashLen int, foldCase bool) (files, dirs map[string]struct{}) {
	if hashLen != 32 {
		hashLen = 20
	}
	names, link, ok := readGitIndexNames(indexPath, hashLen)
	if !ok {
		return nil, nil
	}
	if link != nil {
		if len(link) < hashLen {
			return nil, nil
		}
		sharedHash := link[:hashLen]
		if !allZeroGitHash(sharedHash) {
			sharedPath := filepath.Join(filepath.Dir(indexPath), "sharedindex."+hex.EncodeToString(sharedHash))
			shared, nested, valid := readGitIndexNames(sharedPath, hashLen)
			if !valid || nested != nil {
				return nil, nil
			}
			deleted, used, valid := decodeGitIndexBitmap(link[hashLen:], len(shared))
			if !valid {
				return nil, nil
			}
			replaced, _, valid := decodeGitIndexBitmap(link[hashLen+used:], len(shared))
			if !valid {
				return nil, nil
			}
			merged := make([]string, 0, len(shared))
			replacement := 0
			for i, name := range shared {
				if i < len(replaced) && replaced[i] {
					if replacement >= len(names) || (i < len(deleted) && deleted[i]) {
						return nil, nil
					}
					if names[replacement] != "" {
						name = names[replacement]
					}
					replacement++
				}
				if i >= len(deleted) || !deleted[i] {
					merged = append(merged, name)
				}
			}
			if len(merged)+len(names)-replacement > maxGitIndexEntries {
				return nil, nil
			}
			names = append(merged, names[replacement:]...)
		}
	}
	files = make(map[string]struct{}, min(len(names), 65536))
	dirs = make(map[string]struct{}, min(len(names)/4+8, 16384))
	for _, name := range names {
		key := normalizeIgnoreRelPath(name)
		if key == "" {
			continue
		}
		if foldCase {
			key = strings.ToLower(key)
		}
		files[key] = struct{}{}
		for slash := strings.LastIndexByte(key, '/'); slash > 0; slash = strings.LastIndexByte(key[:slash], '/') {
			parent := key[:slash]
			if _, exists := dirs[parent]; exists {
				break
			}
			dirs[parent] = struct{}{}
		}
	}
	return files, dirs
}

// readGitIndexNames 保留 split-index 替换条目的空路径，交给 link 位图恢复。
func readGitIndexNames(indexPath string, hashLen int) (names []string, link []byte, ok bool) {
	data, err := readFileCapped(indexPath, maxGitIndexFileBytes+1)
	if err != nil || len(data) < 12+hashLen || len(data) > maxGitIndexFileBytes || string(data[:4]) != "DIRC" {
		return nil, nil, false
	}
	version := binary.BigEndian.Uint32(data[4:8])
	count := binary.BigEndian.Uint32(data[8:12])
	if version < 2 || version > 4 || count > maxGitIndexEntries {
		return nil, nil, false
	}
	end := len(data) - hashLen
	fixedLen, pos := 40+hashLen+2, 12
	names = make([]string, 0, min(int(count), 65536))
	previous := ""
	for i := uint32(0); i < count; i++ {
		start := pos
		if fixedLen > end-pos {
			return nil, nil, false
		}
		flags := binary.BigEndian.Uint16(data[pos+40+hashLen : pos+fixedLen])
		pos += fixedLen
		if version >= 3 && flags&0x4000 != 0 {
			pos += 2
			if pos > end {
				return nil, nil, false
			}
		}
		strip := uint64(0)
		if version == 4 {
			var valid bool
			strip, pos, valid = decodeGitVarint(data[:end], pos)
			if !valid || strip > uint64(len(previous)) {
				return nil, nil, false
			}
		}
		nul := bytes.IndexByte(data[pos:end], 0)
		if nul < 0 {
			return nil, nil, false
		}
		name := string(data[pos : pos+nul])
		pos += nul + 1
		if version == 4 {
			name = previous[:len(previous)-int(strip)] + name
			previous = name
		} else {
			pos = start + ((pos - start + 7) &^ 7)
		}
		if pos > end {
			return nil, nil, false
		}
		names = append(names, name)
	}
	for pos < end {
		if end-pos < 8 {
			return nil, nil, false
		}
		size := uint64(binary.BigEndian.Uint32(data[pos+4 : pos+8]))
		if size > uint64(end-pos-8) {
			return nil, nil, false
		}
		if string(data[pos:pos+4]) == "link" {
			link = data[pos+8 : pos+8+int(size)]
		}
		pos += 8 + int(size)
	}
	return names, link, true
}

func allZeroGitHash(hash []byte) bool {
	for _, b := range hash {
		if b != 0 {
			return false
		}
	}
	return true
}

func decodeGitVarint(data []byte, pos int) (val uint64, next int, ok bool) {
	if pos >= len(data) {
		return 0, pos, false
	}
	b := data[pos]
	pos++
	val = uint64(b & 0x7f)
	for b&0x80 != 0 {
		if pos >= len(data) || val >= (^uint64(0)>>7) {
			return 0, pos, false
		}
		b = data[pos]
		pos++
		val = ((val + 1) << 7) | uint64(b&0x7f)
	}
	return val, pos, true
}

// EWAH 按 Git 官方 bitmap-format 解码；内存与迭代次数均由共享索引条目数约束。
func decodeGitIndexBitmap(data []byte, maxBits int) ([]bool, int, bool) {
	if len(data) < 12 {
		return nil, 0, false
	}
	bitCount := uint64(binary.BigEndian.Uint32(data[:4]))
	wordCount := uint64(binary.BigEndian.Uint32(data[4:8]))
	if bitCount > uint64(maxBits) || wordCount > uint64((len(data)-12)/8) {
		return nil, 0, false
	}
	used := 12 + int(wordCount)*8
	lastRLW := uint64(binary.BigEndian.Uint32(data[used-4 : used]))
	if wordCount > 0 && lastRLW >= wordCount {
		return nil, 0, false
	}
	out := make([]bool, int(bitCount))
	bitPos := uint64(0)
	for wi := uint64(0); wi < wordCount; {
		rlw := binary.BigEndian.Uint64(data[8+wi*8 : 16+wi*8])
		wi++
		runWords := (rlw >> 1) & 0xffffffff
		literalWords := rlw >> 33
		if literalWords > wordCount-wi || runWords > (uint64(maxBits)+63)/64 || bitPos > bitCount {
			return nil, 0, false
		}
		runEnd := min(bitCount, bitPos+runWords*64)
		if rlw&1 != 0 {
			for j := bitPos; j < runEnd; j++ {
				out[j] = true
			}
		}
		bitPos += runWords * 64
		for j := uint64(0); j < literalWords; j++ {
			word := binary.BigEndian.Uint64(data[8+wi*8 : 16+wi*8])
			wi++
			for word != 0 {
				bit := bitPos + uint64(bits.TrailingZeros64(word))
				if bit >= bitCount {
					return nil, 0, false
				}
				out[bit] = true
				word &= word - 1
			}
			bitPos += 64
		}
	}
	return out, used, true
}
