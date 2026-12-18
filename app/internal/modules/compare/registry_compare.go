package compare

import (
	"encoding/hex"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
)

// RegistryValue represents one typed Windows registry value.
type RegistryValue struct {
	Encoded string `json:"-"`
	Name    string `json:"name"` // "@" denotes (Default)
	Type    string `json:"type"` // REG_SZ | REG_DWORD | REG_QWORD | REG_BINARY | REG_EXPAND_SZ | REG_MULTI_SZ
	Data    string `json:"data"`
}

// RegistrySnapshot represents a parsed .reg file or live Windows registry subtree.
type RegistrySnapshot struct {
	Source string                              `json:"source"`
	Keys   map[string]map[string]RegistryValue `json:"keys"` // keyPath -> valueName -> RegistryValue
}

// LoadRegistrySource loads either a .reg file or a live Windows registry key path (HKCU\..., HKLM\...).
func LoadRegistrySource(source string, maxKeys int) (RegistrySnapshot, error) {
	s := strings.TrimSpace(source)
	if s == "" {
		return RegistrySnapshot{Keys: map[string]map[string]RegistryValue{}}, nil
	}
	if strings.HasSuffix(strings.ToLower(s), ".reg") {
		raw, err := os.ReadFile(s)
		if err != nil {
			return RegistrySnapshot{}, err
		}
		snap := ParseRegFileBytes(s, raw)
		return snap, nil
	}
	if IsRegistryRootPath(s) {
		return readLiveRegistryTree(s, maxKeys)
	}
	raw, err := os.ReadFile(s)
	if err != nil {
		return RegistrySnapshot{}, err
	}
	return ParseRegFileBytes(s, raw), nil
}

// ParseRegFileBytes parses Windows Registry Editor Version 5.00 / REGEDIT4 .reg files (UTF-16LE or UTF-8).
func ParseRegFileBytes(source string, raw []byte) RegistrySnapshot {
	text, _ := DecodeTextWithEncoding(raw, "auto")
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	snap := RegistrySnapshot{
		Source: source,
		Keys:   map[string]map[string]RegistryValue{},
	}

	var curKey string
	// Join backslash-continued multi-line hex values first.
	var joined []string
	var acc strings.Builder
	for _, line := range lines {
		tr := strings.TrimSpace(line)
		if acc.Len() > 0 {
			if strings.HasSuffix(tr, `\`) {
				acc.WriteString(strings.TrimSuffix(tr, `\`))
			} else {
				acc.WriteString(tr)
				joined = append(joined, acc.String())
				acc.Reset()
			}
			continue
		}
		if strings.HasSuffix(tr, `\`) && strings.Contains(tr, "=") {
			acc.WriteString(strings.TrimSuffix(tr, `\`))
		} else {
			joined = append(joined, tr)
		}
	}
	if acc.Len() > 0 {
		joined = append(joined, acc.String())
	}

	for _, line := range joined {
		if line == "" || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "Windows Registry") || line == "REGEDIT4" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			k := strings.TrimSpace(line[1 : len(line)-1])
			if strings.HasPrefix(k, "-") {
				curKey = ""
				continue
			}
			curKey = canonicalHivePrefix(k)
			if _, ok := snap.Keys[curKey]; !ok {
				snap.Keys[curKey] = map[string]RegistryValue{}
			}
			continue
		}
		if curKey == "" {
			continue
		}
		name, valPart, ok := splitRegAssignment(line)
		if !ok {
			continue
		}
		if valPart == "-" {
			delete(snap.Keys[curKey], name)
			continue
		}
		rv := parseRegValueData(name, valPart)
		rv.Encoded = valPart
		snap.Keys[curKey][name] = rv
	}
	return snap
}

func canonicalHivePrefix(k string) string {
	k = strings.ReplaceAll(strings.TrimSpace(k), "/", `\`)
	upper := strings.ToUpper(k)
	repl := [][2]string{
		{"HKCU", "HKEY_CURRENT_USER"},
		{"HKLM", "HKEY_LOCAL_MACHINE"},
		{"HKCR", "HKEY_CLASSES_ROOT"},
		{"HKU", "HKEY_USERS"},
		{"HKCC", "HKEY_CURRENT_CONFIG"},
	}
	for _, pair := range repl {
		if upper == pair[0] {
			return pair[1]
		}
		if strings.HasPrefix(upper, pair[0]+`\`) {
			return pair[1] + k[len(pair[0]):]
		}
	}
	return k
}

func splitRegAssignment(line string) (name, val string, ok bool) {
	if strings.HasPrefix(line, "@=") {
		return "@", strings.TrimSpace(line[2:]), true
	}
	if !strings.HasPrefix(line, `"`) {
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			return "", "", false
		}
		return strings.TrimSpace(line[:eq]), strings.TrimSpace(line[eq+1:]), true
	}
	var nb strings.Builder
	i := 1
	for i < len(line) {
		if line[i] == '\\' && i+1 < len(line) {
			nb.WriteByte(line[i+1])
			i += 2
			continue
		}
		if line[i] == '"' {
			i++
			break
		}
		nb.WriteByte(line[i])
		i++
	}
	rest := strings.TrimSpace(line[i:])
	if !strings.HasPrefix(rest, "=") {
		return "", "", false
	}
	return nb.String(), strings.TrimSpace(rest[1:]), true
}

func parseRegValueData(name, raw string) RegistryValue {
	low := strings.ToLower(raw)
	switch {
	case len(raw) >= 2 && strings.HasPrefix(raw, `"`) && strings.HasSuffix(raw, `"`):
		inner := raw[1 : len(raw)-1]
		inner = strings.ReplaceAll(inner, `\"`, `"`)
		inner = strings.ReplaceAll(inner, `\\`, `\`)
		return RegistryValue{Name: name, Type: "REG_SZ", Data: inner}
	case strings.HasPrefix(low, "dword:"):
		hexPart := strings.TrimPrefix(low, "dword:")
		if v, err := strconv.ParseUint(hexPart, 16, 32); err == nil {
			return RegistryValue{Name: name, Type: "REG_DWORD", Data: fmt.Sprintf("0x%08x (%d)", v, v)}
		}
		return RegistryValue{Name: name, Type: "REG_DWORD", Data: hexPart}
	case strings.HasPrefix(low, "hex(b):"):
		b := parseCommaHexBytes(raw[7:])
		if len(b) == 8 {
			var v uint64
			for i := 7; i >= 0; i-- {
				v = (v << 8) | uint64(b[i])
			}
			return RegistryValue{Name: name, Type: "REG_QWORD", Data: fmt.Sprintf("0x%016x (%d)", v, v)}
		}
		return RegistryValue{Name: name, Type: "REG_QWORD", Data: strings.ToUpper(hex.EncodeToString(b))}
	case strings.HasPrefix(low, "hex(2):"):
		b := parseCommaHexBytes(raw[7:])
		return RegistryValue{Name: name, Type: "REG_EXPAND_SZ", Data: strings.TrimRight(decodeUTF16(b, true), "\x00")}
	case strings.HasPrefix(low, "hex(7):"):
		b := parseCommaHexBytes(raw[7:])
		parts := strings.Split(strings.TrimRight(decodeUTF16(b, true), "\x00"), "\x00")
		return RegistryValue{Name: name, Type: "REG_MULTI_SZ", Data: strings.Join(parts, " | ")}
	case strings.HasPrefix(low, "hex:"):
		b := parseCommaHexBytes(raw[4:])
		return RegistryValue{Name: name, Type: "REG_BINARY", Data: strings.ToUpper(hex.EncodeToString(b))}
	default:
		return RegistryValue{Name: name, Type: "REG_RAW", Data: raw}
	}
}

func parseCommaHexBytes(s string) []byte {
	parts := strings.Split(s, ",")
	out := make([]byte, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if v, err := strconv.ParseUint(p, 16, 8); err == nil {
			out = append(out, byte(v))
		}
	}
	return out
}

// CompareRegistry compares two RegistrySnapshots into structured rows grouped by registry key path.
func CompareRegistry(left, right RegistrySnapshot) *StructuredCompareResult {
	// Normalize common root prefix when comparing two different subkeys side by side.
	lKeys := normalizeRegistryKeysRelative(left.Keys)
	rKeys := normalizeRegistryKeysRelative(right.Keys)

	keySet := map[string]bool{}
	for k := range lKeys {
		keySet[k] = true
	}
	for k := range rKeys {
		keySet[k] = true
	}
	var sortedKeys []string
	for k := range keySet {
		sortedKeys = append(sortedKeys, k)
	}
	sort.Strings(sortedKeys)

	var rows []StructuredRow
	for _, kp := range sortedKeys {
		lm := lKeys[kp]
		rm := rKeys[kp]
		if len(lm) == 0 && len(rm) == 0 {
			lv, rv := "", ""
			if lm != nil {
				lv = "(key)"
			}
			if rm != nil {
				rv = "(key)"
			}
			r := makeStructRow(kp, "(Key)", lv, rv, false)
			r.ValueTyp = "KEY"
			rows = append(rows, r)
			continue
		}
		valNames := map[string]bool{}
		for vn := range lm {
			valNames[vn] = true
		}
		for vn := range rm {
			valNames[vn] = true
		}
		var sortedVals []string
		for vn := range valNames {
			sortedVals = append(sortedVals, vn)
		}
		sort.Strings(sortedVals)
		for _, vn := range sortedVals {
			lvObj, hasL := lm[vn]
			rvObj, hasR := rm[vn]
			lv, rv, vt := "", "", ""
			if hasL {
				lv = lvObj.Data
				vt = lvObj.Type
			}
			if hasR {
				rv = rvObj.Data
				if vt == "" {
					vt = rvObj.Type
				}
			}
			row := makeStructRow(kp, vn, lv, rv, false)
			row.ValueTyp = vt
			if hasL {
				row.leftReg = &lvObj
			}
			if hasR {
				row.rightReg = &rvObj
			}
			if !hasL {
				row.Status = StatusRightOnly
			} else if !hasR {
				row.Status = StatusLeftOnly
			}
			if hasL && hasR && lvObj.Type == "REG_MULTI_SZ" && !strings.EqualFold(lvObj.Encoded, rvObj.Encoded) {
				row.Status = StatusDiff
			}
			if hasL && hasR && lvObj.Type != rvObj.Type {
				row.Status = StatusDiff
				row.ValueTyp = lvObj.Type + " != " + rvObj.Type
			}
			rows = append(rows, row)
		}
	}

	return finalizeStructuredResult(SessionRegistry, left.Source, right.Source, rows)
}

func normalizeRegistryKeysRelative(m map[string]map[string]RegistryValue) map[string]map[string]RegistryValue {
	return m
}

// ExportRegistryDiffReg exports all differences from a Registry comparison as a Windows .reg 5.00 patch script.
func ExportRegistryDiffReg(res *StructuredCompareResult, takeRight bool) string {
	var b strings.Builder
	b.WriteString("Windows Registry Editor Version 5.00\r\n\r\n")
	if res == nil {
		return b.String()
	}
	byKey := map[string][]StructuredRow{}
	var order []string
	for _, r := range res.Rows {
		if r.Status == StatusSame {
			continue
		}
		if _, ok := byKey[r.Group]; !ok {
			order = append(order, r.Group)
		}
		byKey[r.Group] = append(byKey[r.Group], r)
	}
	for _, kp := range order {
		if !IsRegistryRootPath(kp) || strings.ContainsAny(kp, "\r\n]") {
			return ""
		}
		rows := byKey[kp]
		if len(rows) == 1 && rows[0].ValueTyp == "KEY" {
			v := rows[0].Left
			if takeRight {
				v = rows[0].Right
			}
			if v == "" {
				fmt.Fprintf(&b, "[-%s]\r\n\r\n", kp)
			} else {
				fmt.Fprintf(&b, "[%s]\r\n\r\n", kp)
			}
			continue
		}
		fmt.Fprintf(&b, "[%s]\r\n", kp)
		for _, r := range rows {
			val := r.leftReg
			if takeRight {
				val = r.rightReg
			}
			if strings.ContainsAny(r.Key, "\r\n") {
				return ""
			}
			name := "\"" + escapeRegString(r.Key) + "\""
			if r.Key == "@" {
				name = "@"
			}
			if val == nil {
				fmt.Fprintf(&b, "%s=-\r\n", name)
				continue
			}
			data := val.Encoded
			if data == "" && val.Type == "REG_SZ" {
				data = "\"" + escapeRegString(val.Data) + "\""
			}
			if data == "" || strings.ContainsAny(data, "\r\n") || data == "-" {
				return ""
			}
			fmt.Fprintf(&b, "%s=%s\r\n", name, data)
		}
		b.WriteString("\r\n")
	}
	return b.String()
}

func escapeRegString(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return s
}
