package wslhelper

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"sync"

	"github.com/klauspost/compress/zstd"
)

//go:embed bin_linux_amd64.zst
var compressedLinuxAMD64 []byte

var (
	decodeOnce sync.Once
	decodedELF []byte
	decodedSum string
	decodeErr  error
)

// LinuxAMD64Binary 按需解压内嵌的静态 Linux amd64 扫描器并返回原始 ELF 字节与短哈希标识
func LinuxAMD64Binary() ([]byte, string, error) {
	decodeOnce.Do(func() {
		if len(compressedLinuxAMD64) < 16 {
			decodeErr = errors.New("embedded wsl disk scanner binary is empty")
			return
		}
		dec, err := zstd.NewReader(nil)
		if err != nil {
			decodeErr = err
			return
		}
		defer dec.Close()
		raw, err := dec.DecodeAll(compressedLinuxAMD64, nil)
		if err != nil {
			decodeErr = err
			return
		}
		sum := sha256.Sum256(raw)
		decodedELF = raw
		decodedSum = hex.EncodeToString(sum[:6])
	})
	return decodedELF, decodedSum, decodeErr
}
