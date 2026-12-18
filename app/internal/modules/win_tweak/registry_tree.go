package wintweak

import (
	"fmt"
	"sort"
	"strings"
)

func regPathContains(root, parent, candidateRoot, candidate string) bool {
	return strings.EqualFold(root, candidateRoot) && (strings.EqualFold(parent, candidate) ||
		strings.HasPrefix(strings.ToLower(candidate), strings.ToLower(parent)+`\`))
}

func coveredByRegTrees(trees []RegTreeSnapshot, root, path string) bool {
	for _, tree := range trees {
		if regPathContains(tree.Root, tree.Path, root, path) {
			return true
		}
	}
	return false
}

func specRegTreeTargets(spec TweakSpec) []RegTarget {
	var targets []RegTarget
	for _, ops := range spec.ApplyOps {
		for _, op := range ops {
			if op.Kind == RegDeleteKey || op.Kind == RegCreateKey {
				targets = append(targets, RegTarget{Root: op.Root, Path: op.Path})
			}
		}
	}
	return targets
}

func registryLifecycleTargets(specs []TweakSpec) []RegTarget {
	var targets []RegTarget
	for _, spec := range specs {
		targets = append(targets, specRegTreeTargets(spec)...)
	}
	sort.Slice(targets, func(i, j int) bool {
		return strings.ToLower(targets[i].Root+`\`+targets[i].Path) < strings.ToLower(targets[j].Root+`\`+targets[j].Path)
	})
	unique := targets[:0]
	for _, target := range targets {
		covered := false
		for _, parent := range unique {
			if regPathContains(parent.Root, parent.Path, target.Root, target.Path) {
				covered = true
				break
			}
		}
		if !covered {
			unique = append(unique, target)
		}
	}
	return unique
}

func regTreeRestoreOps(tree RegTreeSnapshot) ([]RegOp, error) {
	if strings.Trim(tree.Path, `\ `) == "" || strings.ContainsRune(tree.Path, 0) {
		return nil, fmt.Errorf("invalid registry tree path")
	}
	ops := []RegOp{{Root: tree.Root, Path: tree.Path, Kind: RegDeleteKey}}
	if !tree.Existed {
		return ops, nil
	}
	if len(tree.Keys) == 0 {
		return nil, fmt.Errorf("registry tree snapshot has no root key")
	}
	keys := append([]RegTreeKey(nil), tree.Keys...)
	sort.Slice(keys, func(i, j int) bool { return len(keys[i].Path) < len(keys[j].Path) })
	if !strings.EqualFold(keys[0].Path, tree.Path) {
		return nil, fmt.Errorf("registry tree snapshot has no root key")
	}
	for _, key := range keys {
		if !regPathContains(tree.Root, tree.Path, tree.Root, key.Path) {
			return nil, fmt.Errorf("registry snapshot key is outside its tree")
		}
		ops = append(ops, RegOp{Root: tree.Root, Path: key.Path, Kind: RegCreateKey})
		for _, value := range key.Values {
			if !strings.EqualFold(value.Root, tree.Root) || !strings.EqualFold(value.Path, key.Path) || !value.ValExisted {
				return nil, fmt.Errorf("invalid registry tree value")
			}
			switch value.Kind {
			case RegDWORD, RegSZ, RegExpandSZ, RegBinary, RegRaw:
			default:
				return nil, fmt.Errorf("invalid registry value kind %q", value.Kind)
			}
			ops = append(ops, RegOp{Root: tree.Root, Path: key.Path, Name: value.Name, Kind: value.Kind,
				DWORDValue: value.DWORDValue, StringValue: value.StringValue, BinaryValue: value.BinaryValue, RawType: value.RawType})
		}
	}
	return ops, nil
}

func (m *MemoryBackend) ReadRegTree(root, path string) (RegTreeSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	tree := RegTreeSnapshot{Root: root, Path: path, Existed: m.Keys[memKeyID(root, path)]}
	if !tree.Existed {
		return tree, nil
	}
	for keyID := range m.Keys {
		parts := strings.SplitN(keyID, `\`, 2)
		if len(parts) != 2 || !regPathContains(root, path, parts[0], parts[1]) {
			continue
		}
		key := RegTreeKey{Path: parts[1]}
		for _, value := range m.Values {
			if strings.EqualFold(value.Root, root) && strings.EqualFold(value.Path, key.Path) {
				value.BinaryValue = append([]byte(nil), value.BinaryValue...)
				key.Values = append(key.Values, value)
			}
		}
		sort.Slice(key.Values, func(i, j int) bool { return key.Values[i].Name < key.Values[j].Name })
		tree.Keys = append(tree.Keys, key)
	}
	sort.Slice(tree.Keys, func(i, j int) bool { return tree.Keys[i].Path < tree.Keys[j].Path })
	return tree, nil
}
