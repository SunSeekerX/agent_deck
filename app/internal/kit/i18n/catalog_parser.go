package i18n

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

const defaultCatalogMapCapacity = 10000

// parseFlatJSONCatalog 以零反射方式直接解析单层扁平 JSON 对象（map[string]string），
// 跳过 @ 前缀元数据键并拒绝重复业务键；完整支持 RFC 8259 字符串转义与 UTF-16 代理对。
func parseFlatJSONCatalog(data []byte) (map[string]string, error) {
	s := string(data)
	n := len(s)
	i := skipJSONWS(s, 0)
	if i >= n || s[i] != '{' {
		return nil, fmt.Errorf("expected '{' at offset %d", i)
	}
	i = skipJSONWS(s, i+1)

	dst := make(map[string]string, defaultCatalogMapCapacity)
	if i < n && s[i] == '}' {
		i = skipJSONWS(s, i+1)
		if i != n {
			return nil, fmt.Errorf("unexpected trailing data at offset %d", i)
		}
		return dst, nil
	}

	scratch := make([]byte, 0, 256)
	for {
		if i >= n || s[i] != '"' {
			return nil, fmt.Errorf("expected string key at offset %d", i)
		}
		var (
			key string
			err error
		)
		key, i, scratch, err = parseFlatJSONString(s, i, scratch)
		if err != nil {
			return nil, err
		}

		i = skipJSONWS(s, i)
		if i >= n || s[i] != ':' {
			return nil, fmt.Errorf("expected ':' after key %q at offset %d", key, i)
		}
		i = skipJSONWS(s, i+1)
		if i >= n || s[i] != '"' {
			return nil, fmt.Errorf("expected string value for key %q at offset %d", key, i)
		}
		var val string
		val, i, scratch, err = parseFlatJSONString(s, i, scratch)
		if err != nil {
			return nil, err
		}

		if !strings.HasPrefix(key, "@") {
			if _, dup := dst[key]; dup {
				return nil, fmt.Errorf("duplicate i18n key %q", key)
			}
			dst[key] = val
		}

		i = skipJSONWS(s, i)
		if i >= n {
			return nil, fmt.Errorf("unexpected EOF inside JSON object")
		}
		if s[i] == ',' {
			i = skipJSONWS(s, i+1)
			continue
		}
		if s[i] == '}' {
			i = skipJSONWS(s, i+1)
			if i != n {
				return nil, fmt.Errorf("unexpected trailing data at offset %d", i)
			}
			return dst, nil
		}
		return nil, fmt.Errorf("expected ',' or '}' at offset %d", i)
	}
}

func skipJSONWS(s string, i int) int {
	n := len(s)
	for i < n {
		switch s[i] {
		case ' ', '\t', '\n', '\r':
			i++
		default:
			return i
		}
	}
	return i
}

func parseFlatJSONString(s string, i int, scratch []byte) (string, int, []byte, error) {
	n := len(s)
	i++ // skip opening '"'
	start := i
	for i < n {
		c := s[i]
		if c == '"' {
			return s[start:i], i + 1, scratch, nil
		}
		if c == '\\' {
			break
		}
		if c < 0x20 {
			return "", i, scratch, fmt.Errorf("unescaped control character 0x%02x at offset %d", c, i)
		}
		i++
	}
	if i >= n {
		return "", i, scratch, fmt.Errorf("unterminated JSON string starting at offset %d", start-1)
	}

	buf := append(scratch[:0], s[start:i]...)
	for i < n {
		c := s[i]
		if c == '"' {
			return string(buf), i + 1, buf, nil
		}
		if c < 0x20 {
			return "", i, buf, fmt.Errorf("unescaped control character 0x%02x at offset %d", c, i)
		}
		if c != '\\' {
			chunkStart := i
			i++
			for i < n && s[i] != '"' && s[i] != '\\' && s[i] >= 0x20 {
				i++
			}
			buf = append(buf, s[chunkStart:i]...)
			continue
		}
		i++ // skip '\'
		if i >= n {
			return "", i, buf, fmt.Errorf("unterminated escape sequence at offset %d", i-1)
		}
		switch s[i] {
		case '"', '\\', '/':
			buf = append(buf, s[i])
			i++
		case 'b':
			buf = append(buf, '\b')
			i++
		case 'f':
			buf = append(buf, '\f')
			i++
		case 'n':
			buf = append(buf, '\n')
			i++
		case 'r':
			buf = append(buf, '\r')
			i++
		case 't':
			buf = append(buf, '\t')
			i++
		case 'u':
			r1, ok := parseHex4(s, i+1)
			if !ok {
				return "", i, buf, fmt.Errorf("invalid \\u escape at offset %d", i-1)
			}
			i += 5
			if utf16.IsSurrogate(r1) {
				if r1 >= 0xD800 && r1 <= 0xDBFF && i+6 <= n && s[i] == '\\' && s[i+1] == 'u' {
					if r2, ok2 := parseHex4(s, i+2); ok2 && r2 >= 0xDC00 && r2 <= 0xDFFF {
						buf = utf8.AppendRune(buf, utf16.DecodeRune(r1, r2))
						i += 6
						continue
					}
				}
				buf = utf8.AppendRune(buf, unicode.ReplacementChar)
			} else {
				buf = utf8.AppendRune(buf, r1)
			}
		default:
			return "", i, buf, fmt.Errorf("invalid escape \\%c at offset %d", s[i], i-1)
		}
	}
	return "", i, buf, fmt.Errorf("unterminated JSON string starting at offset %d", start-1)
}

func parseHex4(s string, pos int) (rune, bool) {
	if pos+4 > len(s) {
		return 0, false
	}
	var v rune
	for j := 0; j < 4; j++ {
		c := s[pos+j]
		v <<= 4
		switch {
		case c >= '0' && c <= '9':
			v |= rune(c - '0')
		case c >= 'a' && c <= 'f':
			v |= rune(c-'a') + 10
		case c >= 'A' && c <= 'F':
			v |= rune(c-'A') + 10
		default:
			return 0, false
		}
	}
	return v, true
}
