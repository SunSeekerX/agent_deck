package disklens

type hardlinkRecord struct {
	ids                      []uint32
	key                      FileIdentity
	alloc, logical, modified int64
}

func (t *ScanTree) RegisterFileLinks(ids []uint32, key FileIdentity) {
	if t == nil || len(ids) == 0 {
		return
	}
	group := append([]uint32(nil), ids...)
	if t.HardlinkGroups == nil {
		t.HardlinkGroups = make(map[uint32][]uint32)
	}
	for _, id := range group {
		t.HardlinkGroups[id] = group
	}
	if key != (FileIdentity{}) {
		if t.HardlinkKeys == nil {
			t.HardlinkKeys = make(map[uint32]FileIdentity)
		}
		t.HardlinkKeys[group[0]] = key
	}
}

func (t *ScanTree) KnownHardlinks() map[FileIdentity]struct{} {
	known := make(map[FileIdentity]struct{}, len(t.HardlinkKeys))
	for _, key := range t.HardlinkKeys {
		known[key] = struct{}{}
	}
	return known
}

func (t *ScanTree) hardlinkRecords(remap func(uint32) (uint32, bool)) []hardlinkRecord {
	var records []hardlinkRecord
	seen := make(map[uint32]bool)
	for _, ids := range t.HardlinkGroups {
		if len(ids) == 0 || seen[ids[0]] {
			continue
		}
		seen[ids[0]] = true
		r := hardlinkRecord{key: t.HardlinkKeys[ids[0]]}
		haveMetadata := false
		for _, id := range ids {
			if id == 0 || int(id) >= len(t.Nodes) || t.Nodes[id].IsDeleted() {
				continue
			}
			n := t.Nodes[id]
			if n.AllocSize > r.alloc {
				r.alloc = n.AllocSize
			}
			if !haveMetadata || n.ModTime >= r.modified {
				r.logical, r.modified = n.LogicalSize, n.ModTime
				haveMetadata = true
			}
			if remap != nil {
				mapped, ok := remap(id)
				if !ok {
					continue
				}
				id = mapped
			}
			r.ids = append(r.ids, id)
		}
		if len(r.ids) > 0 {
			records = append(records, r)
		}
	}
	return records
}

// 后加入的扫描记录提供最新大小；同一文件的范围外链接保留原来的归属位置。
func (t *ScanTree) restoreHardlinks(records []hardlinkRecord) {
	merged := make([]hardlinkRecord, 0, len(records))
	byKey := make(map[FileIdentity]int)
	for _, r := range records {
		if pos, ok := byKey[r.key]; ok && r.key != (FileIdentity{}) {
			merged[pos].ids = append(merged[pos].ids, r.ids...)
			merged[pos].alloc, merged[pos].logical, merged[pos].modified = r.alloc, r.logical, r.modified
		} else {
			if r.key != (FileIdentity{}) {
				byKey[r.key] = len(merged)
			}
			merged = append(merged, r)
		}
	}
	t.HardlinkGroups, t.HardlinkKeys = nil, nil
	parents := make(map[uint32]bool)
	for _, r := range merged {
		live := make([]uint32, 0, len(r.ids))
		seen := make(map[uint32]bool, len(r.ids))
		var primary uint32
		for _, id := range r.ids {
			if id == 0 || int(id) >= len(t.Nodes) || t.Nodes[id].IsDeleted() || t.Nodes[id].IsDir() || seen[id] {
				continue
			}
			seen[id] = true
			live = append(live, id)
			if primary == 0 && !t.Nodes[id].IsHardlink() {
				primary = id
			}
		}
		if len(live) == 0 {
			continue
		}
		if primary == 0 {
			primary = live[0]
		}
		for _, id := range live {
			nd := &t.Nodes[id]
			allocated := int64(0)
			nd.Flags |= FlagHardlink
			if id == primary {
				allocated = r.alloc
				nd.Flags &^= FlagHardlink
			}
			da, dl := allocated-nd.AllocSize, r.logical-nd.LogicalSize
			nd.AllocSize, nd.LogicalSize, nd.ModTime = allocated, r.logical, r.modified
			if da == 0 && dl == 0 {
				continue
			}
			for cur, guard := nd.Parent, 0; guard < 256 && int(cur) < len(t.Nodes); guard++ {
				t.Nodes[cur].AllocSize += da
				t.Nodes[cur].LogicalSize += dl
				parents[cur] = true
				if cur == 0 || t.Nodes[cur].Parent == cur {
					break
				}
				cur = t.Nodes[cur].Parent
			}
		}
		t.RegisterFileLinks(live, r.key)
	}
	for parent := range parents {
		t.resortParentChildren(parent)
	}
}
