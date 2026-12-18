//go:build windows

package compare

import (
	"encoding/binary"
	"fmt"
	"strings"

	"golang.org/x/sys/windows/registry"
)

func readLiveRegistryTree(rawPath string, maxKeys int) (RegistrySnapshot, error) {

	norm := canonicalHivePrefix(rawPath)
	hive, subPath, err := splitWindowsRegHive(norm)
	if err != nil {
		return RegistrySnapshot{}, err
	}
	snap := RegistrySnapshot{
		Source: norm,
		Keys:   map[string]map[string]RegistryValue{},
	}
	visited := 0
	var walkKey func(string, string) error
	walkKey = func(full, rel string) error {
		if maxKeys > 0 && visited >= maxKeys {
			return fmt.Errorf("registry scan limit exceeded (%d)", maxKeys)
		}
		k, err := registry.OpenKey(hive, rel, registry.ENUMERATE_SUB_KEYS|registry.QUERY_VALUE)
		if err != nil {
			return err
		}
		defer k.Close()
		visited++
		values := map[string]RegistryValue{}
		names, err := k.ReadValueNames(-1)
		if err != nil {
			return err
		}
		for _, name := range names {
			value, err := readWindowsRegValue(k, name)
			if err != nil {
				return err
			}
			values[value.Name] = value
		}
		snap.Keys[full] = values
		subs, err := k.ReadSubKeyNames(-1)
		if err != nil {
			return err
		}
		for _, sub := range subs {
			next := sub
			if rel != "" {
				next = rel + "\\" + sub
			}
			if err = walkKey(full+"\\"+sub, next); err != nil {
				return err
			}
		}
		return nil
	}
	if err = walkKey(norm, subPath); err != nil {
		return RegistrySnapshot{}, err
	}
	return snap, nil
}

func splitWindowsRegHive(norm string) (registry.Key, string, error) {
	idx := strings.IndexByte(norm, '\\')
	hiveName := norm
	sub := ""
	if idx >= 0 {
		hiveName = norm[:idx]
		sub = norm[idx+1:]
	}
	switch strings.ToUpper(hiveName) {
	case "HKEY_CURRENT_USER", "HKCU":
		return registry.CURRENT_USER, sub, nil
	case "HKEY_LOCAL_MACHINE", "HKLM":
		return registry.LOCAL_MACHINE, sub, nil
	case "HKEY_CLASSES_ROOT", "HKCR":
		return registry.CLASSES_ROOT, sub, nil
	case "HKEY_USERS", "HKU":
		return registry.USERS, sub, nil
	case "HKEY_CURRENT_CONFIG", "HKCC":
		return registry.CURRENT_CONFIG, sub, nil
	default:
		return 0, "", fmt.Errorf("unknown registry hive: %s", hiveName)
	}
}

func readWindowsRegValue(k registry.Key, name string) (RegistryValue, error) {
	size, typ, err := k.GetValue(name, nil)
	if err != nil {
		return RegistryValue{}, err
	}
	raw := make([]byte, size)
	n, t, err := k.GetValue(name, raw)
	if err != nil {
		return RegistryValue{}, err
	}
	if n != size || typ != t {
		return RegistryValue{}, fmt.Errorf("registry value changed: %s", name)
	}
	if name == "" {
		name = "@"
	}
	var data string
	switch {
	case typ == registry.DWORD && size == 4:
		data = fmt.Sprintf("dword:%08x", binary.LittleEndian.Uint32(raw))
	case typ == registry.SZ && size%2 == 0:
		value := strings.TrimSuffix(decodeUTF16(raw, true), "\x00")
		if !strings.ContainsAny(value, "\x00\r\n") {
			data = "\"" + escapeRegString(value) + "\""
		}
	}
	if data == "" {
		var b strings.Builder
		if typ == registry.BINARY {
			b.WriteString("hex:")
		} else {
			fmt.Fprintf(&b, "hex(%x):", typ)
		}
		for i, v := range raw {
			if i != 0 {
				b.WriteByte(',')
			}
			fmt.Fprintf(&b, "%02x", v)
		}
		data = b.String()
	}
	v := parseRegValueData(name, data)
	v.Encoded = data
	return v, nil
}
