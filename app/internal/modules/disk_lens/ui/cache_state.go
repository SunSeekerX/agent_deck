package ui

import (
	"strings"

	disklens "agent_deck/internal/modules/disk_lens"
)

func (m *Module) invalidateDeletedDiskRoots(target disklens.ScanTarget, deleted []string) {
	fallback := ""
	deletedAncestor := func(candidate string) string {
		ancestor := ""
		for _, p := range deleted {
			if disklens.ContainsDeletePath(target, p, candidate) && (ancestor == "" || len(p) < len(ancestor)) {
				ancestor = p
			}
		}
		return ancestor
	}
	for id, tree := range m.diskWS.AnalyzedTrees {
		if tree == nil || !diskTargetSameScope(tree.Target, target) {
			continue
		}
		if ancestor := deletedAncestor(tree.RootPrefix); ancestor != "" {
			delete(m.diskWS.AnalyzedTrees, id)
			if m.diskWS.ActiveTree == tree || m.diskWS.SelectedTargetID == id {
				fallback = ancestor
				m.setActiveDiskTreeLocked(nil)
			}
		}
	}
	kept := m.diskWS.Targets[:0]
	for _, t := range m.diskWS.Targets {
		if diskTargetSameScope(t, target) && deletedAncestor(t.Path) != "" {
			if m.diskWS.SelectedTargetID == t.ID {
				fallback = deletedAncestor(t.Path)
			}
			continue
		}
		kept = append(kept, t)
	}
	m.diskWS.Targets = kept
	if m.diskWS.BrowseMode && diskTargetSameScope(m.diskWS.BrowseTarget, target) {
		if ancestor := deletedAncestor(m.diskWS.BrowsePath); ancestor != "" {
			fallback = ancestor
		}
	}
	if fallback == "" {
		return
	}
	parent, ok := disklens.ParentDirPath(target, fallback)
	if !ok {
		return
	}
	base := target
	if target.Kind == disklens.TargetWSL {
		base = disklens.RelocatedFolderTarget(target, "/")
	} else if len(target.Path) >= 2 && target.Path[1] == ':' {
		base.Kind = disklens.TargetDrive
		base.Path = strings.ToUpper(target.Path[:2]) + `\`
		base.ID, base.Label = "drive:"+strings.ToLower(target.Path[:2]), strings.ToUpper(target.Path[:2])
	} else {
		base = disklens.RelocatedFolderTarget(target, parent)
	}
	found := false
	for _, t := range m.diskWS.Targets {
		if t.ID == base.ID {
			base, found = t, true
			break
		}
	}
	if !found {
		m.diskWS.Targets = append(m.diskWS.Targets, base)
	}
	m.diskWS.SelectedTargetID = base.ID
	m.setActiveDiskTreeLocked(m.diskWS.AnalyzedTrees[base.ID])
	m.diskWS.BrowseMode = true
	m.diskWS.FlatDirty = true
	m.diskWS.DrillRoot = 0
	m.clearDiskSelection()
	m.openDiskBrowseDir(base, parent, true)
}

func (m *Module) relocateRenamedDiskRoots(target disklens.ScanTarget, oldPath, newName string) {
	parent, ok := disklens.ParentDirPath(target, oldPath)
	if !ok {
		return
	}
	m.stopDiskFlatSearchLocked()
	newPath := disklens.JoinTargetPath(target, parent, newName)
	rebase := func(p string) (string, bool) {
		if !disklens.ContainsDeletePath(target, oldPath, p) {
			return "", false
		}
		rel, contained := disklens.RelativeTargetPath(target, oldPath, p)
		if !contained {
			return "", false
		}
		return disklens.JoinTargetPath(target, newPath, rel), true
	}
	idChanges := make(map[string]string)
	var relocated []*disklens.ScanTree
	for id, tree := range m.diskWS.AnalyzedTrees {
		if tree == nil || !diskTargetSameScope(tree.Target, target) {
			continue
		}
		if root, changed := rebase(tree.RootPrefix); changed {
			delete(m.diskWS.AnalyzedTrees, id)
			tree.RelocateRoot(root)
			idChanges[id] = tree.Target.ID
			relocated = append(relocated, tree)
			m.reattributeDiskTreeLocked(tree)
		}
	}
	for _, tree := range relocated {
		m.diskWS.AnalyzedTrees[tree.Target.ID] = tree
	}
	for i, t := range m.diskWS.Targets {
		if !diskTargetSameScope(t, target) {
			continue
		}
		if root, changed := rebase(t.Path); changed {
			relocatedTarget := disklens.RelocatedFolderTarget(t, root)
			idChanges[t.ID] = relocatedTarget.ID
			m.diskWS.Targets[i] = relocatedTarget
		}
	}
	if id, changed := idChanges[m.diskWS.SelectedTargetID]; changed {
		m.diskWS.SelectedTargetID = id
	}
	if diskTargetSameScope(m.diskWS.BrowseTarget, target) {
		if root, changed := rebase(m.diskWS.BrowseTarget.Path); changed {
			m.diskWS.BrowseTarget = disklens.RelocatedFolderTarget(m.diskWS.BrowseTarget, root)
		}
		if p, changed := rebase(m.diskWS.BrowsePath); changed {
			m.diskWS.BrowsePath = p
			m.clearDiskBrowseSelection()
		}
	}
	m.diskWS.FlatDirty = true
}
