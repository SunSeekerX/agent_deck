package termkit

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	clipboardImageDirName       = "clipboard_images"
	clipboardImagePrefix        = "clipboard_"
	clipboardImageMaxKeepFiles  = 100
	clipboardImageMaxKeepPeriod = 7 * 24 * time.Hour
)

var (
	pngMagicHeader         = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	seqKittyPasteEventsOn  = []byte("\x1b[?5522h")
	seqKittyPasteEventsOff = []byte("\x1b[?5522l")
	seqKittySoftReset      = []byte("\x1b[!p")

	// ErrInvalidClipboardPNG 表示剪贴板图像不是有效的 PNG 数据。
	ErrInvalidClipboardPNG = errors.New("termkit: invalid clipboard PNG data")
)

// IsValidPNG 校验字节切片是否包含合法的 PNG 文件头与最小有效长度。
func IsValidPNG(data []byte) bool {
	return len(data) >= 24 && bytes.HasPrefix(data, pngMagicHeader)
}

// DefaultClipboardImageFilename 生成无空格、下划线连接的默认剪贴板图像文件名。
func DefaultClipboardImageFilename(now time.Time) string {
	if now.IsZero() {
		now = time.Now()
	}
	return fmt.Sprintf("%s%s.png", clipboardImagePrefix, now.Format("20060102_150405"))
}

// NextAvailableImagePath 在 dir 目录下生成不覆盖已有文件的唯一图片路径（如 image.png、image_1.png、image_2.png）。
func NextAvailableImagePath(dir, baseName, ext string) (string, error) {
	cleanDir := filepath.Clean(strings.TrimSpace(dir))
	if cleanDir == "" || cleanDir == "." {
		return "", errors.New("termkit: target directory is empty")
	}
	name := strings.TrimSpace(baseName)
	if name == "" {
		name = "image"
	}
	suffix := strings.TrimSpace(ext)
	if suffix == "" {
		suffix = ".png"
	}
	if !strings.HasPrefix(suffix, ".") {
		suffix = "." + suffix
	}
	first := filepath.Join(cleanDir, name+suffix)
	if _, err := os.Stat(first); os.IsNotExist(err) {
		return first, nil
	}
	for i := 1; i <= 9999; i++ {
		cand := filepath.Join(cleanDir, fmt.Sprintf("%s_%d%s", name, i, suffix))
		if _, err := os.Stat(cand); os.IsNotExist(err) {
			return cand, nil
		}
	}
	return filepath.Join(cleanDir, fmt.Sprintf("%s_%d%s", name, time.Now().UnixNano(), suffix)), nil
}

// ReserveAndSaveClipboardImage atomically claims the next free image filename
// (image.png, image_1.png, ...) via O_CREATE|O_EXCL before writing pngBytes so
// concurrent image pastes can never pick the same name or overwrite each other.
func ReserveAndSaveClipboardImage(dir, baseName, ext string, pngBytes []byte) (string, error) {
	if !IsValidPNG(pngBytes) {
		return "", ErrInvalidClipboardPNG
	}
	cleanDir := filepath.Clean(strings.TrimSpace(dir))
	if cleanDir == "" || cleanDir == "." {
		return "", errors.New("termkit: target directory is empty")
	}
	if err := os.MkdirAll(cleanDir, 0o755); err != nil {
		return "", err
	}
	name := strings.TrimSpace(baseName)
	if name == "" {
		name = "image"
	}
	suffix := strings.TrimSpace(ext)
	if suffix == "" {
		suffix = ".png"
	}
	if !strings.HasPrefix(suffix, ".") {
		suffix = "." + suffix
	}

	tryCreate := func(cand string) (*os.File, error) {
		return os.OpenFile(cand, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	}

	var f *os.File
	var chosen string
	var err error

	first := filepath.Join(cleanDir, name+suffix)
	f, err = tryCreate(first)
	if err == nil {
		chosen = first
	} else if !errors.Is(err, os.ErrExist) {
		return "", err
	}
	if f == nil {
		for i := 1; i <= 9999; i++ {
			cand := filepath.Join(cleanDir, fmt.Sprintf("%s_%d%s", name, i, suffix))
			f, err = tryCreate(cand)
			if err == nil {
				chosen = cand
				break
			}
			if !errors.Is(err, os.ErrExist) {
				return "", err
			}
		}
	}
	if f == nil {
		var rnd [4]byte
		_, _ = rand.Read(rnd[:])
		cand := filepath.Join(cleanDir, fmt.Sprintf("%s_%d_%s%s", name, time.Now().UnixNano(), hex.EncodeToString(rnd[:]), suffix))
		f, err = tryCreate(cand)
		if err != nil {
			return "", err
		}
		chosen = cand
	}

	if _, werr := f.Write(pngBytes); werr != nil {
		_ = f.Close()
		_ = os.Remove(chosen)
		return "", werr
	}
	if cerr := f.Close(); cerr != nil {
		_ = os.Remove(chosen)
		return "", cerr
	}
	return chosen, nil
}

// SaveClipboardImageAtomic 校验 PNG 合法性后通过同目录临时文件原子写入目标路径。
func SaveClipboardImageAtomic(targetPath string, pngBytes []byte) error {
	if !IsValidPNG(pngBytes) {
		return ErrInvalidClipboardPNG
	}
	cleanTarget := filepath.Clean(strings.TrimSpace(targetPath))
	if cleanTarget == "" || cleanTarget == "." {
		return errors.New("termkit: target path is empty")
	}
	parent := filepath.Dir(cleanTarget)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(parent, ".agentdeck_img_*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(pngBytes); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, cleanTarget); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// SaveClipboardImageToTemp 将剪贴板 PNG 原子保存到可控临时目录并返回绝对路径，同时按条数与时间窗自动清理过期截图。
func SaveClipboardImageToTemp(baseDir string, pngBytes []byte, now time.Time) (string, error) {
	if !IsValidPNG(pngBytes) {
		return "", ErrInvalidClipboardPNG
	}
	if now.IsZero() {
		now = time.Now()
	}
	dir := strings.TrimSpace(baseDir)
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "agentdeck_clipboard")
	} else {
		dir = filepath.Join(filepath.Clean(dir), clipboardImageDirName)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}

	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	fileName := fmt.Sprintf("%s%s_%s.png", clipboardImagePrefix, now.Format("20060102_150405"), hex.EncodeToString(rnd[:]))
	target := filepath.Join(dir, fileName)
	if err := SaveClipboardImageAtomic(target, pngBytes); err != nil {
		return "", err
	}
	PruneClipboardImageDir(dir, now, clipboardImageMaxKeepFiles, clipboardImageMaxKeepPeriod)
	return target, nil
}

// PruneClipboardImageDir 清理目录内过期或超限的 AgentDeck 临时剪贴板截图（仅触及 clipboard_*.png）。
func PruneClipboardImageDir(dir string, now time.Time, maxFiles int, maxAge time.Duration) {
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	type item struct {
		path    string
		modTime time.Time
	}
	kept := make([]item, 0, len(entries))
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if !strings.HasPrefix(name, clipboardImagePrefix) || !strings.HasSuffix(strings.ToLower(name), ".png") {
			continue
		}
		info, err := ent.Info()
		if err != nil {
			continue
		}
		full := filepath.Join(dir, name)
		if maxAge > 0 && now.Sub(info.ModTime()) > maxAge {
			_ = os.Remove(full)
			continue
		}
		kept = append(kept, item{path: full, modTime: info.ModTime()})
	}
	if maxFiles > 0 && len(kept) > maxFiles {
		sort.Slice(kept, func(i, j int) bool {
			return kept[i].modTime.After(kept[j].modTime)
		})
		for _, stale := range kept[maxFiles:] {
			_ = os.Remove(stale.path)
		}
	}
}

// ResolveDialogDefaultDirForTerminal 将终端当前工作目录转换为 Windows 文件保存对话框可直接打开的本机/WSL UNC 目录。
func ResolveDialogDefaultDirForTerminal(curDir string, isWSL bool, distro string) string {
	raw := strings.TrimSpace(curDir)
	if raw == "" {
		return ""
	}
	// Windows 盘符或 UNC 路径直接返回
	if strings.HasPrefix(raw, `\\`) || (len(raw) >= 2 && raw[1] == ':' && ((raw[0] >= 'A' && raw[0] <= 'Z') || (raw[0] >= 'a' && raw[0] <= 'z'))) {
		return filepath.Clean(raw)
	}
	if strings.HasPrefix(raw, "/") {
		norm := strings.TrimRight(strings.ReplaceAll(raw, `\`, "/"), "/")
		if norm == "" {
			norm = "/"
		}
		// /mnt/<drive> 或 /mnt/<drive>/... -> <DRIVE>:\...
		low := strings.ToLower(norm)
		if len(norm) >= 6 && strings.HasPrefix(low, "/mnt/") && ((norm[5] >= 'a' && norm[5] <= 'z') || (norm[5] >= 'A' && norm[5] <= 'Z')) && (len(norm) == 6 || norm[6] == '/') {
			drive := strings.ToUpper(norm[5:6])
			rest := ""
			if len(norm) > 7 {
				rest = strings.ReplaceAll(norm[7:], "/", `\`)
			}
			if rest == "" {
				return drive + `:\`
			}
			return drive + `:\` + rest
		}
		if isWSL && strings.TrimSpace(distro) != "" {
			sub := strings.ReplaceAll(strings.TrimPrefix(norm, "/"), "/", `\`)
			if sub == "" {
				return `\\wsl.localhost\` + strings.TrimSpace(distro)
			}
			return `\\wsl.localhost\` + strings.TrimSpace(distro) + `\` + sub
		}
	}
	return ""
}

// HasKittyPasteEventsMode 检测终端输出块中是否包含 Kitty 剪贴板协议（DECSET/DECRST 5522）或软重置（DECSTR）序列。
func HasKittyPasteEventsMode(chunk []byte) (active bool, found bool) {
	if len(chunk) == 0 {
		return false, false
	}
	onIdx := bytes.LastIndex(chunk, seqKittyPasteEventsOn)
	offIdx := bytes.LastIndex(chunk, seqKittyPasteEventsOff)
	if resetIdx := bytes.LastIndex(chunk, seqKittySoftReset); resetIdx > offIdx {
		offIdx = resetIdx
	}
	if onIdx < 0 && offIdx < 0 {
		return false, false
	}
	return onIdx > offIdx, true
}
