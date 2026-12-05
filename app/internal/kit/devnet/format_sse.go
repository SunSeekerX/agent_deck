//go:build !mygo_noinspector

package devnet

import "strings"

// sanitizeSSE 按空行划分事件，合并 data 后脱敏；保留注释、元数据与原有换行风格。
func sanitizeSSE(body string) string {
	var lines []string
	var dataLines []int
	var data []string
	var dataEnding, dataBOM string
	flush := func() {
		if len(dataLines) == 0 {
			return
		}
		payload := strings.Join(data, "\n")
		safe := sanitizeBodyPayload(payload, "application/json")
		if safe != payload && safe != strings.TrimSpace(payload) {
			ending := dataEnding
			if ending == "" {
				ending = "\n"
			}
			lines[dataLines[0]] = dataBOM + "data: " + strings.ReplaceAll(safe, "\n", ending+"data: ") + dataEnding
			for _, idx := range dataLines[1:] {
				lines[idx] = ""
			}
		}
		dataLines = dataLines[:0]
		data = data[:0]
	}

	for offset := 0; offset < len(body); {
		end := len(body)
		if idx := strings.IndexAny(body[offset:], "\r\n"); idx >= 0 {
			end = offset + idx
		}
		next := end
		if next < len(body) {
			next++
			if body[end] == '\r' && next < len(body) && body[next] == '\n' {
				next++
			}
		}
		line, ending := body[offset:end], body[end:next]
		bom := ""
		if offset == 0 && strings.HasPrefix(line, "\ufeff") {
			bom = "\ufeff"
			line = strings.TrimPrefix(line, bom)
		}
		lines = append(lines, body[offset:next])
		offset = next
		if line == "" {
			flush()
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		if field != "data" {
			continue
		}
		if len(dataLines) == 0 {
			dataEnding, dataBOM = ending, bom
		}
		dataLines = append(dataLines, len(lines)-1)
		data = append(data, strings.TrimPrefix(value, " "))
	}
	// 捕获预览可能在事件或凭据中途截断，末尾未派发事件也必须脱敏。
	flush()
	return strings.Join(lines, "")
}
