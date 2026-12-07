//go:build windows

package wintweak

import (
	"errors"
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	winreg "golang.org/x/sys/windows/registry"
)

var procRegSetRawValue = windows.NewLazySystemDLL("advapi32.dll").NewProc("RegSetValueExW")

func (w *windowsBackend) ReadRegTree(root, path string) (RegTreeSnapshot, error) {
	tree := RegTreeSnapshot{Root: root, Path: path}
	if strings.Trim(path, `\ `) == "" {
		return tree, fmt.Errorf("cannot snapshot an entire registry hive")
	}
	rk, err := openRootKey(root)
	if err != nil {
		return tree, err
	}
	var bytesRead int
	var walk func(string, int) error
	walk = func(current string, depth int) error {
		if depth > 64 || len(tree.Keys) >= 10000 {
			return fmt.Errorf("registry tree exceeds snapshot limits")
		}
		key, err := winreg.OpenKey(rk, current, winreg.READ)
		if err != nil {
			if depth == 0 && errors.Is(err, winreg.ErrNotExist) {
				return nil
			}
			return err
		}
		defer key.Close()
		if depth == 0 {
			tree.Existed = true
		}
		node := RegTreeKey{Path: current}
		names, err := key.ReadValueNames(-1)
		if err != nil {
			return err
		}
		for _, name := range names {
			size, _, err := key.GetValue(name, nil)
			if err != nil {
				return err
			}
			if size > 16*1024*1024-bytesRead {
				return fmt.Errorf("registry values exceed snapshot limits")
			}
			data := make([]byte, size)
			n, kind, err := key.GetValue(name, data)
			if err != nil || n > len(data) {
				return fmt.Errorf("registry value changed while being snapshotted: %s: %w", name, err)
			}
			bytesRead += n
			node.Values = append(node.Values, RegSnapshotValue{Root: root, Path: current, Name: name,
				KeyExisted: true, ValExisted: true, Kind: RegRaw, RawType: kind, BinaryValue: data[:n]})
		}
		tree.Keys = append(tree.Keys, node)
		subkeys, err := key.ReadSubKeyNames(-1)
		if err != nil {
			return err
		}
		for _, subkey := range subkeys {
			if err := walk(current+`\`+subkey, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	err = walk(path, 0)
	return tree, err
}

func setRawRegValue(key winreg.Key, name string, kind uint32, data []byte) error {
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	var ptr *byte
	if len(data) > 0 {
		ptr = &data[0]
	}
	code, _, _ := procRegSetRawValue.Call(uintptr(key), uintptr(unsafe.Pointer(namePtr)), 0,
		uintptr(kind), uintptr(unsafe.Pointer(ptr)), uintptr(len(data)))
	if code != 0 {
		return windows.Errno(code)
	}
	return nil
}
