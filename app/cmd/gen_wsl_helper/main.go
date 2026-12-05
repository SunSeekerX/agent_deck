package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/klauspost/compress/zstd"
)

// gen_wsl_helper 交叉编译纯 Go 静态 Linux WSL 极速扫描器并以 Zstd 最高压缩率打包至 internal/modules/disk_lens/wslhelper/
func main() {
	wd, err := os.Getwd()
	if err != nil {
		fatal(err)
	}
	// 支持从 app/ 目录运行
	outDir := filepath.Join(wd, "internal", "modules", "disk_lens", "wslhelper")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		fatal(err)
	}

	tmpBin := filepath.Join(os.TempDir(), "agent_deck_diskscan_wsl_amd64")
	defer os.Remove(tmpBin)

	cmd := exec.Command("go", "build", "-trimpath", "-ldflags=-s -w", "-o", tmpBin, "./cmd/diskscan_wsl")
	cmd.Env = append(os.Environ(),
		"CGO_ENABLED=0",
		"GOOS=linux",
		"GOARCH=amd64",
	)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		fatal(fmt.Errorf("cross-compile diskscan_wsl: %w", err))
	}

	raw, err := os.ReadFile(tmpBin)
	if err != nil {
		fatal(err)
	}
	sum := sha256.Sum256(raw)

	var compressed bytes.Buffer
	enc, err := zstd.NewWriter(&compressed, zstd.WithEncoderLevel(zstd.SpeedBestCompression))
	if err != nil {
		fatal(err)
	}
	if _, err := enc.Write(raw); err != nil {
		fatal(err)
	}
	if err := enc.Close(); err != nil {
		fatal(err)
	}

	outPath := filepath.Join(outDir, "bin_linux_amd64.zst")
	if err := os.WriteFile(outPath, compressed.Bytes(), 0o644); err != nil {
		fatal(err)
	}
	fmt.Printf("generated %s (raw=%d KB, zstd=%d KB, sha256=%s)\n",
		outPath, len(raw)/1024, compressed.Len()/1024, hex.EncodeToString(sum[:8]))
}

func fatal(err error) {
	fmt.Fprintf(os.Stderr, "gen_wsl_helper: %v\n", err)
	os.Exit(1)
}
