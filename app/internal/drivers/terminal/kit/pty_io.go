package termkit

import (
	"io"
	"strings"
)

// DefaultPTYWriteChunkBytes 是单次写入 ConPTY/PTY 管道的默认分片上限（64 KiB），
// 对齐 Windows Terminal ConptyConnection::WriteInput 零人工延时直写模型：
// 绝不插入人工 sleep（避免 Windows 15.6ms 定时器粒度造成粘贴“打字机效果”），同时完整处理短写。
const DefaultPTYWriteChunkBytes = 64 * 1024

// WriteAllChunked 将 data 按 chunkSize 连续写满到 w（零人工延时）：
// 依赖底层 OS 管道/SSH 流自然背压，消除分片 sleep 带来的粘贴卡顿与打字机效果，同时循环处理部分写入避免丢尾部。
func WriteAllChunked(w io.Writer, data []byte, chunkSize int) (int, error) {
	if w == nil || len(data) == 0 {
		return 0, nil
	}
	if chunkSize <= 0 {
		chunkSize = DefaultPTYWriteChunkBytes
	}
	total := 0
	for len(data) > 0 {
		step := len(data)
		if step > chunkSize {
			step = chunkSize
		}
		chunk := data[:step]
		for len(chunk) > 0 {
			n, err := w.Write(chunk)
			if n > 0 {
				total += n
				chunk = chunk[n:]
			}
			if err != nil {
				return total, err
			}
			if n == 0 {
				return total, io.ErrShortWrite
			}
		}
		data = data[step:]
	}
	return total, nil
}

// FilterPasteText 对齐 Windows Terminal Utils::FilterStringForPaste：
// 过滤 C0（除 Tab/LF/CR 外）与 DEL/C1 控制字符，阻止剪贴板内容通过 ESC[201~ 提前逃逸 Bracketed Paste。
func FilterPasteText(s string) string {
	if s == "" {
		return ""
	}
	needsFilter := false
	for _, r := range s {
		if isUnsafePasteControlRune(r) {
			needsFilter = true
			break
		}
	}
	if !needsFilter {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if !isUnsafePasteControlRune(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func isUnsafePasteControlRune(r rune) bool {
	if r >= 0x20 && r < 0x7f {
		return false
	}
	if r > 0x9f {
		return false
	}
	return r != '\t' && r != '\n' && r != '\r'
}
