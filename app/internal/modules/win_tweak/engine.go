package wintweak

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/kit/i18n"
)

// Backend 抽象底层 Windows 注册表/服务/命令行读写，便于隔离单元测试与演示模式无缝运行
type Backend interface {
	ProbeSystem(ctx context.Context) (SystemOverview, []AppXApp, []CuratedSoftware, error)
	ReadRegValue(root, path, name string) (RegSnapshotValue, error)
	ReadRegTree(root, path string) (RegTreeSnapshot, error)
	RegKeyExists(root, path string) (bool, error)
	ApplyRegOps(ops []RegOp) error
	RestoreRegSnapshots(snaps []RegSnapshotValue) error
	ReadSpecial(ctx context.Context, specialID string, sys SystemOverview) (value string, supported bool, err error)
	ApplySpecial(ctx context.Context, specialID, value string, sys SystemOverview) error
	ApplyElevatedBatch(ctx context.Context, regOps []RegOp, restoreSnaps []RegSnapshotValue, specials []SpecialApplyItem, sys SystemOverview) error
	NotifyShellChanged()
	RestartExplorer(ctx context.Context) error
	FlushDNSCache(ctx context.Context) error
	RefreshIconCache(ctx context.Context) error
	LaunchQuickTool(tool QuickTool) error
	OpenHostsFile() error
	RelaunchAsAdmin() error
	CreateRestorePoint(ctx context.Context, description string) error
}

// SpecialApplyItem 描述一条待执行的特殊系统调优项（服务、UCPD、休眠、BBR2、更新策略等）
type SpecialApplyItem struct {
	SpecialID string `json:"specialId"`
	Value     string `json:"value"`
}

// Service 协调 Windows 11 调优扫描、变更预览、自动快照备份、事务执行与一键回退
type Service struct {
	backend Backend
	snapDir string
	dataDir string
	maxKeep int
}

// NewService 创建绑定到指定后端与数据目录的调优服务
func NewService(backend Backend, snapDir, dataDir string, maxKeep int) *Service {
	if backend == nil {
		backend = NewPlatformBackend()
	}
	if maxKeep <= 0 {
		maxKeep = 20
	}
	return &Service{
		backend: backend,
		snapDir: snapDir,
		dataDir: dataDir,
		maxKeep: maxKeep,
	}
}

// Backend 返回底层后端实例（供平台维护操作与测试使用）
func (s *Service) Backend() Backend {
	return s.backend
}

// Scan 全量探测当前系统软硬件态势、全部调优项真实状态、预装 AppX 与常用软件安装状态
func (s *Service) Scan(ctx context.Context) ScanReport {
	start := time.Now()
	sys, appx, sw, err := s.backend.ProbeSystem(ctx)
	rep := ScanReport{
		System:    sys,
		States:    make(map[string]TweakState, len(builtinTweaks)),
		AppX:      appx,
		Software:  sw,
		ScannedAt: time.Now(),
	}
	if err != nil {
		rep.ScanError = err.Error()
	}

	for _, spec := range Catalog() {
		rep.States[spec.ID] = s.probeSpec(ctx, spec, sys)
	}
	rep.ElapsedMs = time.Since(start).Milliseconds()
	return rep
}

// ProbeSpecs 仅增量探测指定调优项 ID 列表的真实状态，供应用/回滚后局部刷新避免全量重扫。
func (s *Service) ProbeSpecs(ctx context.Context, sys SystemOverview, specIDs []string) map[string]TweakState {
	out := make(map[string]TweakState, len(specIDs))
	for _, id := range specIDs {
		if _, done := out[id]; done {
			continue
		}
		spec, ok := FindSpec(id)
		if !ok {
			continue
		}
		out[id] = s.probeSpec(ctx, spec, sys)
	}
	return out
}

func (s *Service) probeSpec(ctx context.Context, spec TweakSpec, sys SystemOverview) TweakState {
	st := TweakState{
		SpecID:    spec.ID,
		Supported: true,
	}
	if spec.MinBuild > 0 && sys.BuildNumber > 0 && sys.BuildNumber < spec.MinBuild {
		st.Supported = false
	}
	if spec.MaxBuild > 0 && sys.BuildNumber > 0 && sys.BuildNumber > spec.MaxBuild {
		st.Supported = false
	}
	if spec.RequiresS0 && !sys.SupportsModernStandby {
		st.Supported = false
	}
	if spec.SpecialID != "" {
		val, supported, err := s.backend.ReadSpecial(ctx, spec.SpecialID, sys)
		st.Supported = st.Supported && supported
		if err != nil {
			st.ReadError = err.Error()
			st.CurrentValue = spec.DefaultValue
			st.CurrentLabel = spec.OptionLabel(st.CurrentValue)
			return st
		}
		if val == "" {
			val = spec.DefaultValue
		}
		st.CurrentValue = val
		st.CurrentLabel = spec.OptionLabel(val)
		st.Modified = val != spec.DefaultValue
		return st
	}

	if spec.Detect == nil {
		st.CurrentValue = spec.DefaultValue
		st.CurrentLabel = spec.OptionLabel(st.CurrentValue)
		return st
	}

	rule := spec.Detect
	if rule.CheckKey {
		exists, err := s.backend.RegKeyExists(rule.Target.Root, rule.Target.Path)
		if err != nil {
			st.ReadError = err.Error()
			st.CurrentValue = spec.DefaultValue
			st.CurrentLabel = spec.OptionLabel(st.CurrentValue)
			return st
		}
		if exists {
			st.CurrentValue = rule.ExistsValue
		} else {
			st.CurrentValue = rule.AbsentValue
		}
		st.CurrentLabel = spec.OptionLabel(st.CurrentValue)
		st.Modified = st.CurrentValue != spec.DefaultValue
		return st
	}

	for _, ov := range rule.Overrides {
		ovVal, oerr := s.backend.ReadRegValue(ov.Target.Root, ov.Target.Path, ov.Target.Name)
		if oerr != nil {
			if ov.RequireVal != "" || spec.ID == "disable_mspinyin_cht_switch" {
				st.ReadError = oerr.Error()
				st.CurrentValue = spec.DefaultValue
				st.CurrentLabel = spec.OptionLabel(st.CurrentValue)
				return st
			}
			continue
		}
		if ov.RequireVal != "" && ov.MismatchVal != "" {
			if !ovVal.ValExisted || ovVal.Kind != ov.Kind || encodeRegValForMatch(ovVal, ov.Kind) != ov.RequireVal {
				st.CurrentValue = ov.MismatchVal
				st.CurrentLabel = spec.OptionLabel(st.CurrentValue)
				st.Modified = st.CurrentValue != spec.DefaultValue
				return st
			}
			continue
		}
		if !ovVal.ValExisted {
			if ov.MissingVal != "" {
				st.CurrentValue = ov.MissingVal
				st.CurrentLabel = spec.OptionLabel(st.CurrentValue)
				st.Modified = st.CurrentValue != spec.DefaultValue
				return st
			}
			continue
		}
		ovKey := encodeRegValForMatch(ovVal, ov.Kind)
		if mapped, ok := ov.ValueMap[ovKey]; ok {
			st.CurrentValue = mapped
			st.CurrentLabel = spec.OptionLabel(st.CurrentValue)
			st.Modified = st.CurrentValue != spec.DefaultValue
			return st
		}
		if mappedCI, ok := lookupCaseInsensitive(ov.ValueMap, ovKey); ok {
			st.CurrentValue = mappedCI
			st.CurrentLabel = spec.OptionLabel(st.CurrentValue)
			st.Modified = st.CurrentValue != spec.DefaultValue
			return st
		}
	}

	val, err := s.backend.ReadRegValue(rule.Target.Root, rule.Target.Path, rule.Target.Name)
	if err != nil {
		st.ReadError = err.Error()
		st.CurrentValue = rule.MissingVal
		if st.CurrentValue == "" {
			st.CurrentValue = spec.DefaultValue
		}
		st.CurrentLabel = spec.OptionLabel(st.CurrentValue)
		st.Modified = st.CurrentValue != spec.DefaultValue
		return st
	}

	if !val.ValExisted {
		st.CurrentValue = rule.MissingVal
		if st.CurrentValue == "" {
			st.CurrentValue = spec.DefaultValue
		}
		st.CurrentLabel = spec.OptionLabel(st.CurrentValue)
		st.Modified = st.CurrentValue != spec.DefaultValue
		return st
	}

	rawKey := encodeRegValForMatch(val, rule.Kind)
	if spec.ID == "disable_ime_toggle_hotkeys" && val.Kind != rule.Kind {
		rawKey = ""
	}
	if mapped, ok := rule.ValueMap[rawKey]; ok {
		st.CurrentValue = mapped
	} else if mappedCI, ok := lookupCaseInsensitive(rule.ValueMap, rawKey); ok {
		st.CurrentValue = mappedCI
	} else {
		st.CurrentValue = rule.MissingVal
		if st.CurrentValue == "" {
			st.CurrentValue = spec.DefaultValue
		}
	}
	st.CurrentLabel = spec.OptionLabel(st.CurrentValue)
	st.Modified = st.CurrentValue != spec.DefaultValue
	return st
}

func encodeRegValForMatch(v RegSnapshotValue, expectedKind RegValueKind) string {
	k := v.Kind
	if k == "" {
		k = expectedKind
	}
	switch k {
	case RegDWORD:
		return strconv.FormatUint(uint64(v.DWORDValue), 10)
	case RegBinary:
		return strings.ToLower(hex.EncodeToString(v.BinaryValue))
	default:
		return strings.TrimSpace(v.StringValue)
	}
}

func lookupCaseInsensitive(m map[string]string, key string) (string, bool) {
	for k, v := range m {
		if strings.EqualFold(strings.TrimSpace(k), strings.TrimSpace(key)) {
			return v, true
		}
	}
	return "", false
}

// PreviewPlan 基于当前扫描状态生成批量调优的前后对比计划（自动跳过当前系统版本不支持的项）
func PreviewPlan(states map[string]TweakState, targets []PresetItem) []PlannedChange {
	plan := make([]PlannedChange, 0, len(targets))
	for _, item := range targets {
		spec, ok := FindSpec(item.SpecID)
		if !ok {
			continue
		}
		before := spec.DefaultValue
		unsupported := false
		if st, exists := states[spec.ID]; exists {
			if st.CurrentValue != "" {
				before = st.CurrentValue
			}
			if !st.Supported {
				unsupported = true
			}
		}
		plan = append(plan, PlannedChange{
			Spec:        spec,
			BeforeValue: before,
			BeforeLabel: spec.OptionLabel(before),
			AfterValue:  item.Value,
			AfterLabel:  spec.OptionLabel(item.Value),
			NoOp:        before == item.Value || unsupported,
		})
	}
	return plan
}

// ApplySingle 安全应用单条调优项：先留档可回退快照（含永久 baseline），再写入并记录变更日志
func (s *Service) ApplySingle(ctx context.Context, sys SystemOverview, states map[string]TweakState, specID, targetValue string) (ApplyResult, error) {
	spec, ok := FindSpec(specID)
	if !ok {
		return ApplyResult{}, i18n.NewError("t_wintweak_err_spec_not_found", "未找到调优项: {id}", i18n.Args{"id": specID}, nil)
	}
	title := fmt.Sprintf("%s -> %s", spec.Title, spec.OptionLabel(targetValue))
	return s.ApplyBatch(ctx, sys, states, title, []PresetItem{{SpecID: specID, Value: targetValue}})
}

// ApplyBatch 事务式批量应用多条调优项：自动快照备份 -> 权限分流执行 -> 记录全局可回退变更日志
func (s *Service) ApplyBatch(ctx context.Context, sys SystemOverview, states map[string]TweakState, actionTitle string, items []PresetItem) (ApplyResult, error) {
	for _, item := range items {
		if state, ok := states[item.SpecID]; ok && state.ReadError != "" {
			return ApplyResult{}, i18n.NewError("t_wintweak_err_snapshot_create_aborted", "修改前创建系统调优快照失败（已中止写入）", nil, fmt.Errorf("%s: %s", item.SpecID, state.ReadError))
		}
	}
	plan := PreviewPlan(states, items)
	active := make([]PlannedChange, 0, len(plan))
	skipped := 0
	for _, ch := range plan {
		if ch.NoOp {
			skipped++
			continue
		}
		active = append(active, ch)
	}
	if len(active) == 0 {
		return ApplyResult{
			ActionTitle:  actionTitle,
			SkippedCount: skipped,
			DiffPreview:  i18n.Lookup("t_wintweak_diff_no_op", "（目标项均已处于目标状态，无需修改）"),
		}, nil
	}

	// 1. 变更前强制采集受影响注册表项与特殊项的精确原始状态
	snapPayload := SnapshotPayload{
		SchemaVersion: 2,
		CreatedAt:     time.Now().UTC(),
		ActionTitle:   actionTitle,
		SystemBuild:   sys.FullBuild,
		Changes:       make([]SnapshotChange, 0, len(active)),
		SpecialBefore: map[string]string{},
	}

	activeSpecs := make([]TweakSpec, len(active))
	for i, change := range active {
		activeSpecs[i] = change.Spec
	}
	for _, target := range registryLifecycleTargets(activeSpecs) {
		tree, err := s.backend.ReadRegTree(target.Root, target.Path)
		if err != nil {
			return ApplyResult{}, i18n.NewError("t_wintweak_err_snapshot_create_aborted", "修改前创建系统调优快照失败（已中止写入）", nil, err)
		}
		snapPayload.RegTrees = append(snapPayload.RegTrees, tree)
	}

	seenReg := map[string]bool{}
	var userRegOps []RegOp
	var machineRegOps []RegOp
	var userSpecials []SpecialApplyItem
	var machineSpecials []SpecialApplyItem
	needsAdmin := false
	res := ApplyResult{
		ActionTitle:  actionTitle,
		SkippedCount: skipped,
	}

	for _, ch := range active {
		spec := ch.Spec
		snapPayload.Changes = append(snapPayload.Changes, SnapshotChange{
			SpecID:      spec.ID,
			Title:       spec.Title,
			BeforeValue: ch.BeforeValue,
			BeforeLabel: ch.BeforeLabel,
			AfterValue:  ch.AfterValue,
			AfterLabel:  ch.AfterLabel,
			Scope:       spec.Scope,
			Effect:      spec.Effect,
		})
		if spec.Scope == ScopeMachine {
			needsAdmin = true
		}
		switch spec.Effect {
		case EffectExplorer:
			res.NeedsExplorer = true
		case EffectSignOut:
			res.NeedsSignOut = true
		case EffectReboot:
			res.NeedsReboot = true
		}

		if spec.SpecialID != "" {
			snapPayload.SpecialBefore[spec.SpecialID] = ch.BeforeValue
			spItem := SpecialApplyItem{
				SpecialID: spec.SpecialID,
				Value:     ch.AfterValue,
			}
			if spec.Scope == ScopeMachine {
				machineSpecials = append(machineSpecials, spItem)
			} else {
				userSpecials = append(userSpecials, spItem)
			}
			continue
		}

		ops := spec.ApplyOps[ch.AfterValue]
		for _, op := range ops {
			if op.Kind != RegDeleteKey && op.Kind != RegCreateKey && !coveredByRegTrees(snapPayload.RegTrees, op.Root, op.Path) {
				key := regSnapMapKey(op.Root, op.Path, op.Name)
				if !seenReg[key] {
					previous, err := s.backend.ReadRegValue(op.Root, op.Path, op.Name)
					if err != nil {
						return ApplyResult{}, i18n.NewError("t_wintweak_err_snapshot_create_aborted", "修改前创建系统调优快照失败（已中止写入）", nil, err)
					}
					seenReg[key] = true
					snapPayload.RegSnapshots = append(snapPayload.RegSnapshots, previous)
				}
			}
			if isMachineRegRoot(op.Root) {
				machineRegOps = append(machineRegOps, op)
				needsAdmin = true
			} else {
				userRegOps = append(userRegOps, op)
			}
		}
	}

	// 2. 强制写前留档快照（首次修改同时固化永不裁剪的 baseline 初始默认备份）
	snapMeta, err := saveWinTweakSnapshot(s.snapDir, snapPayload, s.maxKeep)
	if err != nil {
		return ApplyResult{}, i18n.NewError("t_wintweak_err_snapshot_create_aborted", "修改前创建系统调优快照失败（已中止写入）", nil, err)
	}
	res.SnapshotPath = snapMeta.SnapPath
	res.BaselineCreated = snapMeta.BaselineCreated

	// 3. 按当前权限安全分流执行：用户态（含 ScopeUser SpecialID）始终在当前登录用户上下文直接执行，
	// 防止非管理员跨管理员账户 UAC 提权时误写入管理员账户的 HKCU / 语言配置；仅系统级项在非管理员时走单次 UAC 提权。
	if len(userRegOps) > 0 {
		if err := s.backend.ApplyRegOps(userRegOps); err != nil {
			return res, i18n.NewError("t_wintweak_err_apply_user_reg", "应用用户级注册表设置失败", nil, err)
		}
	}
	for _, sp := range userSpecials {
		if err := s.backend.ApplySpecial(ctx, sp.SpecialID, sp.Value, sys); err != nil {
			return res, i18n.NewError("t_wintweak_err_apply_special", "应用系统项 {id} 失败", i18n.Args{"id": sp.SpecialID}, err)
		}
	}
	if len(machineRegOps) > 0 || len(machineSpecials) > 0 {
		if needsAdmin && !sys.IsAdmin {
			res.UsedElevation = true
			if err := s.backend.ApplyElevatedBatch(ctx, machineRegOps, nil, machineSpecials, sys); err != nil {
				return res, err
			}
		} else {
			if len(machineRegOps) > 0 {
				if err := s.backend.ApplyRegOps(machineRegOps); err != nil {
					return res, i18n.NewError("t_wintweak_err_apply_machine_reg", "应用系统级注册表设置失败", nil, err)
				}
			}
			for _, sp := range machineSpecials {
				if err := s.backend.ApplySpecial(ctx, sp.SpecialID, sp.Value, sys); err != nil {
					return res, i18n.NewError("t_wintweak_err_apply_special", "应用系统项 {id} 失败", i18n.Args{"id": sp.SpecialID}, err)
				}
			}
		}
	}

	s.backend.NotifyShellChanged()

	res.AppliedCount = len(active)
	res.AppliedChanges = snapPayload.Changes
	res.DiffPreview = BuildSnapshotDiff(snapPayload.Changes)

	// 4. 写入全局变更记录（支持在「更新记录」页与本页双向一键回退）
	if strings.TrimSpace(s.dataDir) != "" {
		rec, logErr := appcfg.AppendChangeLog(s.dataDir, appcfg.ChangeRecord{
			Category:     "wintweak",
			Action:       i18n.Lookup("t_wintweak_changelog_action_apply", "Windows 系统优化"),
			ActionCode:   "wintweak_apply",
			AgentID:      "win11_tweak",
			AgentName:    i18n.Lookup("t_wintweak_changelog_agent_name", "Win 优化"),
			EnvID:        "windows",
			EnvLabel:     firstNonEmpty(strings.TrimSpace(sys.OSName+" "+sys.DisplayVersion), i18n.Lookup("t_wintweak_env_local_windows", "Windows 本机")),
			TargetPath:   SnapshotBucketTargetPath,
			SnapshotPath: snapMeta.SnapPath,
			Files: []appcfg.RollbackFileEntry{{
				TargetPath:    SnapshotBucketTargetPath,
				SnapshotPath:  snapMeta.SnapPath,
				ExistedBefore: true,
				Kind:          RollbackKindWinTweak,
			}},
			Summary:      actionTitle,
			AddedLines:   len(active),
			RemovedLines: len(active),
			DiffPreview:  res.DiffPreview,
		})
		if logErr == nil {
			res.ChangeRecordID = rec.ID
		}
	}

	return res, nil
}

// RollbackFromSnapshot 读取指定调优快照文件并精确还原全部受影响的注册表项与系统服务
func (s *Service) RollbackFromSnapshot(ctx context.Context, sys SystemOverview, snapPath string) (ApplyResult, error) {
	raw, err := os.ReadFile(snapPath)
	if err != nil {
		return ApplyResult{}, i18n.NewError("t_wintweak_err_snapshot_read", "读取调优快照失败", nil, err)
	}
	var payload SnapshotPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return ApplyResult{}, i18n.NewError("t_wintweak_err_snapshot_parse", "解析调优快照失败", nil, err)
	}
	if len(payload.Changes) == 0 && len(payload.RegSnapshots) == 0 && len(payload.RegTrees) == 0 {
		return ApplyResult{}, i18n.NewError("t_wintweak_err_snapshot_empty", "快照内容为空，无法回退", nil, nil)
	}
	if containsLegacyIMECleanup(payload) {
		return ApplyResult{}, legacyIMESnapshotError()
	}

	if payload.SchemaVersion > 2 {
		return ApplyResult{}, i18n.NewError("t_wintweak_err_snapshot_parse", "解析调优快照失败", nil, fmt.Errorf("unsupported snapshot schema %d", payload.SchemaVersion))
	}
	if payload.SchemaVersion < 2 {
		for _, change := range payload.Changes {
			if spec, ok := FindSpec(change.SpecID); ok && specUsesKeyLifecycleOp(spec) {
				return ApplyResult{}, i18n.NewError("t_wintweak_err_legacy_tree_snapshot", "旧快照缺少「{name}」的完整注册表备份，已中止回滚并保留当前设置。", i18n.Args{"name": spec.Title}, nil)
			}
		}
	}
	var treeOps []RegOp
	for _, tree := range payload.RegTrees {
		ops, err := regTreeRestoreOps(tree)
		if err != nil {
			return ApplyResult{}, i18n.NewError("t_wintweak_err_snapshot_parse", "解析调优快照失败", nil, err)
		}
		treeOps = append(treeOps, ops...)
	}

	// 回退前仅增量探测本次回退涉及项的当前状态并拍保护快照，避免触发全量重扫
	specIDs := make([]string, 0, len(payload.Changes))
	for _, ch := range payload.Changes {
		specIDs = append(specIDs, ch.SpecID)
	}
	curStates := s.ProbeSpecs(ctx, sys, specIDs)
	preItems := make([]PresetItem, 0, len(payload.Changes))
	for _, ch := range payload.Changes {
		preItems = append(preItems, PresetItem{SpecID: ch.SpecID, Value: ch.BeforeValue})
	}
	preSnapTitle := i18n.Lookupf("t_wintweak_rollback_pre_backup_title", "回退前保护快照: {title}", i18n.Args{"title": payload.ActionTitle})
	preSnapPayload, err := s.captureCurrentForRollback(sys, curStates, preSnapTitle, payload)
	if err != nil {
		return ApplyResult{}, i18n.NewError("t_wintweak_err_pre_backup_failed", "回退前保护备份失败（已中止还原）", nil, err)
	}
	preMeta, err := saveWinTweakSnapshot(s.snapDir, preSnapPayload, s.maxKeep)
	if err != nil {
		return ApplyResult{}, i18n.NewError("t_wintweak_err_pre_backup_failed", "回退前保护备份失败（已中止还原）", nil, err)
	}

	var userRestoreSnaps []RegSnapshotValue
	var machineRestoreSnaps []RegSnapshotValue
	var userRegOps []RegOp
	var machineRegOps []RegOp
	var userSpecials []SpecialApplyItem
	var machineSpecials []SpecialApplyItem
	needsAdmin := false
	res := ApplyResult{
		ActionTitle:  i18n.Lookupf("t_wintweak_rollback_action_title", "回退: {title}", i18n.Args{"title": payload.ActionTitle}),
		SnapshotPath: preMeta.SnapPath,
	}

	// 1. 精确还原原始注册表快照（覆盖普通 DWORD / SZ / Binary / 删除新建键）
	for _, rs := range payload.RegSnapshots {
		if coveredByRegTrees(payload.RegTrees, rs.Root, rs.Path) {
			continue
		}
		if isMachineRegRoot(rs.Root) {
			machineRestoreSnaps = append(machineRestoreSnaps, rs)
			needsAdmin = true
		} else {
			userRestoreSnaps = append(userRestoreSnaps, rs)
		}
	}

	// 2. 还原键级创建/删除类项（CheckKey、RegDeleteKey/RegCreateKey）与 SpecialID 项
	for _, ch := range payload.Changes {
		spec, ok := FindSpec(ch.SpecID)
		if !ok {
			continue
		}
		if spec.Scope == ScopeMachine {
			needsAdmin = true
		}
		switch spec.Effect {
		case EffectExplorer:
			res.NeedsExplorer = true
		case EffectSignOut:
			res.NeedsSignOut = true
		case EffectReboot:
			res.NeedsReboot = true
		}
		if spec.SpecialID != "" {
			restoreVal := ch.BeforeValue
			if v, ok := payload.SpecialBefore[spec.SpecialID]; ok && v != "" {
				restoreVal = v
			}
			spItem := SpecialApplyItem{
				SpecialID: spec.SpecialID,
				Value:     restoreVal,
			}
			if spec.Scope == ScopeMachine {
				machineSpecials = append(machineSpecials, spItem)
			} else {
				userSpecials = append(userSpecials, spItem)
			}
			continue
		}
	}
	for _, op := range treeOps {
		if isMachineRegRoot(op.Root) {
			machineRegOps = append(machineRegOps, op)
			needsAdmin = true
		} else {
			userRegOps = append(userRegOps, op)
		}
	}

	if len(userRestoreSnaps) > 0 {
		if err := s.backend.RestoreRegSnapshots(userRestoreSnaps); err != nil {
			return res, i18n.NewError("t_wintweak_err_restore_user_reg", "还原用户级注册表快照失败", nil, err)
		}
	}
	if len(userRegOps) > 0 {
		if err := s.backend.ApplyRegOps(userRegOps); err != nil {
			return res, i18n.NewError("t_wintweak_err_restore_user_key", "还原用户级注册表键失败", nil, err)
		}
	}
	for _, sp := range userSpecials {
		if err := s.backend.ApplySpecial(ctx, sp.SpecialID, sp.Value, sys); err != nil {
			return res, i18n.NewError("t_wintweak_err_restore_special", "还原系统项 {id} 失败", i18n.Args{"id": sp.SpecialID}, err)
		}
	}

	if len(machineRestoreSnaps) > 0 || len(machineRegOps) > 0 || len(machineSpecials) > 0 {
		if needsAdmin && !sys.IsAdmin {
			res.UsedElevation = true
			if err := s.backend.ApplyElevatedBatch(ctx, machineRegOps, machineRestoreSnaps, machineSpecials, sys); err != nil {
				return res, err
			}
		} else {
			if len(machineRestoreSnaps) > 0 {
				if err := s.backend.RestoreRegSnapshots(machineRestoreSnaps); err != nil {
					return res, i18n.NewError("t_wintweak_err_restore_machine_reg", "还原系统级注册表快照失败", nil, err)
				}
			}
			if len(machineRegOps) > 0 {
				if err := s.backend.ApplyRegOps(machineRegOps); err != nil {
					return res, i18n.NewError("t_wintweak_err_restore_machine_key", "还原系统级注册表键失败", nil, err)
				}
			}
			for _, sp := range machineSpecials {
				if err := s.backend.ApplySpecial(ctx, sp.SpecialID, sp.Value, sys); err != nil {
					return res, i18n.NewError("t_wintweak_err_restore_special", "还原系统项 {id} 失败", i18n.Args{"id": sp.SpecialID}, err)
				}
			}
		}
	}

	s.backend.NotifyShellChanged()

	reversed := make([]SnapshotChange, 0, len(payload.Changes))
	for _, ch := range payload.Changes {
		reversed = append(reversed, SnapshotChange{
			SpecID:      ch.SpecID,
			Title:       ch.Title,
			BeforeValue: ch.AfterValue,
			BeforeLabel: ch.AfterLabel,
			AfterValue:  ch.BeforeValue,
			AfterLabel:  ch.BeforeLabel,
			Scope:       ch.Scope,
			Effect:      ch.Effect,
		})
	}
	res.AppliedCount = len(reversed)
	res.AppliedChanges = reversed
	res.DiffPreview = BuildSnapshotDiff(reversed)
	_ = preItems

	if strings.TrimSpace(s.dataDir) != "" {
		rec, logErr := appcfg.AppendChangeLog(s.dataDir, appcfg.ChangeRecord{
			Category:     "rollback",
			Action:       i18n.Lookup("t_wintweak_changelog_action_revert", "回退 Windows 优化"),
			ActionCode:   "wintweak_revert",
			AgentID:      "win11_tweak",
			AgentName:    i18n.Lookup("t_wintweak_changelog_agent_name", "Win 优化"),
			EnvID:        "windows",
			EnvLabel:     firstNonEmpty(strings.TrimSpace(sys.OSName+" "+sys.DisplayVersion), i18n.Lookup("t_wintweak_env_local_windows", "Windows 本机")),
			TargetPath:   SnapshotBucketTargetPath,
			SnapshotPath: preMeta.SnapPath,
			Files: []appcfg.RollbackFileEntry{{
				TargetPath:    SnapshotBucketTargetPath,
				SnapshotPath:  preMeta.SnapPath,
				ExistedBefore: true,
				Kind:          RollbackKindWinTweak,
			}},
			Summary: i18n.Lookupf("t_wintweak_changelog_rollback_summary", "已回退「{title}」（恢复 {count} 项）", i18n.Args{
				"title": payload.ActionTitle,
				"count": len(reversed),
			}),
			AddedLines:   len(reversed),
			RemovedLines: len(reversed),
			DiffPreview:  res.DiffPreview,
		})
		if logErr == nil {
			res.ChangeRecordID = rec.ID
		}
	}
	return res, nil
}

func (s *Service) captureCurrentForRollback(sys SystemOverview, curStates map[string]TweakState, title string, target SnapshotPayload) (SnapshotPayload, error) {
	pre := SnapshotPayload{
		SchemaVersion: 2,
		CreatedAt:     time.Now().UTC(),
		ActionTitle:   title,
		SystemBuild:   sys.FullBuild,
		SpecialBefore: map[string]string{},
	}
	for _, tree := range target.RegTrees {
		current, err := s.backend.ReadRegTree(tree.Root, tree.Path)
		if err != nil {
			return pre, err
		}
		pre.RegTrees = append(pre.RegTrees, current)
	}
	for _, value := range target.RegSnapshots {
		if coveredByRegTrees(pre.RegTrees, value.Root, value.Path) {
			continue
		}
		current, err := s.backend.ReadRegValue(value.Root, value.Path, value.Name)
		if err != nil {
			return pre, err
		}
		pre.RegSnapshots = append(pre.RegSnapshots, current)
	}
	for _, change := range target.Changes {
		spec, ok := FindSpec(change.SpecID)
		if !ok {
			continue
		}
		state, ok := curStates[spec.ID]
		if !ok || state.ReadError != "" {
			return pre, fmt.Errorf("cannot read current state of %s: %s", spec.ID, state.ReadError)
		}
		current := firstNonEmpty(state.CurrentValue, spec.DefaultValue)
		if spec.SpecialID != "" {
			pre.SpecialBefore[spec.SpecialID] = current
		}
		pre.Changes = append(pre.Changes, SnapshotChange{
			SpecID: spec.ID, Title: spec.Title,
			BeforeValue: current, BeforeLabel: spec.OptionLabel(current),
			AfterValue: change.BeforeValue, AfterLabel: change.BeforeLabel,
			Scope: spec.Scope, Effect: spec.Effect,
		})
	}
	return pre, nil
}

func regSnapMapKey(root, path, name string) string {
	return strings.ToUpper(strings.TrimSpace(root)) + `\` + strings.ToLower(strings.Trim(strings.TrimSpace(path), `\`)) + "|" + strings.ToLower(strings.TrimSpace(name))
}

func specUsesKeyLifecycleOp(spec TweakSpec) bool {
	return len(specRegTreeTargets(spec)) > 0
}

// CombineWSLFeatureStates 将 WSL 与 VirtualMachinePlatform 两个独立系统功能的状态组合为精确枚举值，
// 防止仅启用 WSL 1 的机器误报为 WSL 2 全部启用，并保障回滚时按原样恢复两个功能。
func CombineWSLFeatureStates(wslEnabled, vmpEnabled bool) string {
	switch {
	case wslEnabled && vmpEnabled:
		return "enabled"
	case wslEnabled && !vmpEnabled:
		return "wsl1_only"
	case !wslEnabled && vmpEnabled:
		return "vmp_only"
	default:
		return "disabled"
	}
}

// parseWinTweakAppxSubkey 按 MSIX PackageFullName 规范（<Name>_<Version>_<Arch>_<ResID>_<PubID>）解析包名与版本。
func parseWinTweakAppxSubkey(fullName string) (name, version string, ok bool) {
	full := strings.TrimSpace(fullName)
	idx4 := strings.LastIndexByte(full, '_')
	if idx4 <= 0 || idx4+1 >= len(full) {
		return "", "", false
	}
	idx3 := strings.LastIndexByte(full[:idx4], '_')
	if idx3 <= 0 {
		return "", "", false
	}
	idx2 := strings.LastIndexByte(full[:idx3], '_')
	if idx2 <= 0 {
		return "", "", false
	}
	idx1 := strings.LastIndexByte(full[:idx2], '_')
	if idx1 <= 0 {
		return "", "", false
	}
	name = full[:idx1]
	version = full[idx1+1 : idx2]
	if name == "" || version == "" {
		return "", "", false
	}
	return name, version, true
}

// parseTaskXMLDisabled 解析 Windows 计划任务 XML 文件（兼容 UTF-16LE BOM 与 UTF-8），判断任务是否已禁用。
func parseTaskXMLDisabled(raw []byte) (disabled bool, ok bool) {
	if len(raw) == 0 {
		return false, false
	}
	var text string
	if len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE {
		text = decodeUTF16LEASCII(raw[2:])
	} else if len(raw) >= 4 && raw[1] == 0 && raw[3] == 0 {
		text = decodeUTF16LEASCII(raw)
	} else {
		if len(raw) >= 3 && raw[0] == 0xEF && raw[1] == 0xBB && raw[2] == 0xBF {
			raw = raw[3:]
		}
		text = string(raw)
	}
	lo := strings.ToLower(text)
	if !strings.Contains(lo, "<task") {
		return false, false
	}
	// 优先仅检查 <settings>...</settings> 段，避免误匹配触发器内部的 <Enabled>
	section := lo
	if sIdx := strings.Index(lo, "<settings"); sIdx >= 0 {
		if eIdx := strings.Index(lo[sIdx:], "</settings>"); eIdx > 0 {
			section = lo[sIdx : sIdx+eIdx]
		}
	}
	if strings.Contains(section, "<enabled>false</enabled>") {
		return true, true
	}
	if strings.Contains(section, "<enabled>true</enabled>") || strings.Contains(lo, "<settings") {
		return false, true
	}
	return false, false
}

func decodeUTF16LEASCII(b []byte) string {
	n := len(b) / 2
	out := make([]byte, 0, n)
	for i := 0; i+1 < len(b); i += 2 {
		lo, hi := b[i], b[i+1]
		if hi == 0 {
			out = append(out, lo)
		}
	}
	return string(out)
}

// isUltimatePowerSchemeName 判断当前激活电源方案 GUID 或本地化友好名称是否为「卓越性能」。
func isUltimatePowerSchemeName(guid, friendlyName string) bool {
	g := strings.ToLower(strings.Trim(strings.TrimSpace(guid), "{}"))
	if g == "e9a42b02-d5df-448d-aa00-03f14749eb61" {
		return true
	}
	lo := strings.ToLower(friendlyName)
	return strings.Contains(lo, "ultimate") || strings.Contains(friendlyName, "卓越")
}

// ParsePowerCfgModernStandby 分区解析 `powercfg /a` 输出，仅在“可用睡眠状态”段内匹配 S0 现代待机，
// 避免把“此系统上没有以下睡眠状态 / not available”段落中列出的 S0 误判为固件支持。
func ParsePowerCfgModernStandby(output string) bool {
	if strings.TrimSpace(output) == "" {
		return false
	}
	isNotAvailableHeader := func(lo string) bool {
		negatives := []string{
			"not available",
			"没有以下",
			"沒有以下",
			"不可用",
			"无法使用",
			"無法使用",
			"nicht verfügbar",
			"nicht verfugbar",
			"non disponible",
			"no están disponibles",
			"no estan disponibles",
			"利用できません",
			"사용할 수 없",
			"недоступны",
			"nie są dostępne",
			"não estão disponíveis",
			"tidak tersedia",
			"kullanılamıyor",
			"không khả dụng",
			"non disponibili",
			"غير متوفر",
		}
		for _, neg := range negatives {
			if strings.Contains(lo, neg) {
				return true
			}
		}
		return false
	}
	isS0Line := func(lo string) bool {
		return strings.Contains(lo, "s0 low power idle") ||
			strings.Contains(lo, "s0 低功耗空闲") ||
			strings.Contains(lo, "s0 低電源閒置") ||
			strings.Contains(lo, "(s0") ||
			strings.Contains(lo, "( s0") ||
			strings.Contains(lo, "connected standby")
	}

	inAvailableSection := false
	seenFirstHeader := false
	for _, rawLine := range strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" {
			continue
		}
		indented := strings.HasPrefix(rawLine, " ") || strings.HasPrefix(rawLine, "\t")
		lo := strings.ToLower(trimmed)
		if !indented {
			if isNotAvailableHeader(lo) {
				break
			}
			if strings.HasSuffix(trimmed, ":") || strings.HasSuffix(trimmed, "：") {
				if seenFirstHeader {
					// 已进入第二个非缩进分段（即“不可用”段，兼容任意未枚举语言）
					break
				}
				seenFirstHeader = true
				inAvailableSection = true
				continue
			}
		}
		if inAvailableSection && indented && isS0Line(lo) {
			return true
		}
	}
	return false
}

// BuildSnapshotDiff 生成清晰的注册表/系统项前后变化文本，供确认窗与更新记录页展示
func BuildSnapshotDiff(changes []SnapshotChange) string {
	if len(changes) == 0 {
		return i18n.Lookup("t_wintweak_diff_empty", "（无变更）")
	}
	var b strings.Builder
	for i, ch := range changes {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(fmt.Sprintf("- %s: %s\n+ %s: %s", ch.Title, ch.BeforeLabel, ch.Title, ch.AfterLabel))
	}
	return b.String()
}

// CreateRestorePoint 创建 Windows 系统还原点（按需自动启用系统还原并触发单次 UAC 提权）
func (s *Service) CreateRestorePoint(ctx context.Context, description string) error {
	return s.backend.CreateRestorePoint(ctx, description)
}

func isMachineRegRoot(root string) bool {
	switch strings.ToUpper(strings.TrimSpace(root)) {
	case "HKCU", "HKEY_CURRENT_USER":
		return false
	default:
		return true
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// =========================================================================
// MemoryBackend：全隔离内存模拟后端（供单元测试与 --demo 演示模式使用，零触碰宿主系统）
// =========================================================================

type MemoryBackend struct {
	mu          sync.Mutex
	isDemo      bool
	System      SystemOverview
	Keys        map[string]bool
	Values      map[string]RegSnapshotValue
	Specials    map[string]string
	AppX        []AppXApp
	Software    []CuratedSoftware
	ElevatedLog int
	Notified    int
}

// NewDemoBackend 构建逼真的 Windows 11 24H2 内存演示环境
func NewDemoBackend() *MemoryBackend {
	b := &MemoryBackend{
		isDemo: true,
		System: SystemOverview{
			OSName:                i18n.Lookup("t_wintweak_demo_os_name", "Windows 11 专业版"),
			DisplayVersion:        "24H2",
			BuildNumber:           26100,
			FullBuild:             "26100.3775",
			Arch:                  "amd64",
			IsWin11:               true,
			IsAdmin:               false,
			CPU:                   "AMD Ryzen 9 9950X 16-Core Processor",
			MemoryTotalGB:         64.0,
			GPU:                   "NVIDIA GeForce RTX 4090 (24 GB)",
			DiskSummary:           "NVMe SSD 2.0 TB + 4.0 TB",
			UCPDServiceDisabled:   false,
			UCPDTaskDisabled:      false,
			UCPDStatusLabel:       i18n.Lookup("t_wintweak_status_ucpd_enabled_24h2", "已启用（24H2 默认保护中）"),
			DefenderPresent:       true,
			DefenderRunning:       true,
			DefenderRealtime:      true,
			DefenderTamper:        true,
			DefenderStatusLabel:   i18n.Lookup("t_wintweak_status_defender_rt_tamper", "运行中 · 实时保护与篡改防护已开启"),
			WinGetAvailable:       true,
			WinGetVersion:         "v1.10.340",
			PowerShellPath:        `C:\Program Files\PowerShell\7\pwsh.exe`,
			SupportsModernStandby: true,
			ScannedAt:             time.Now(),
			ElapsedMs:             142,
		},
		Keys:   map[string]bool{},
		Values: map[string]RegSnapshotValue{},
		Specials: map[string]string{
			"win_target_release": "disabled",
			"win_update_pause":   "disabled",
			"win_sudo":           "inline",
			"hibernate":          "disabled",
			"reserved_storage":   "enabled",
			"bbr2":               "cubic",
			"ucpd":               "enabled",
			"service_pcasvc":     "enabled",
			"service_dps":        "enabled",
			"service_sysmain":    "enabled",
			"service_wsearch":    "enabled",
			"service_diagtrack":  "enabled",
			"service_wsaifabric": "auto",
			"opt_sandbox":        "disabled",
			"opt_wsl":            "enabled",
			"telemetry_tasks":    "disabled",
			"ultimate_power":     "balanced",
		},
		AppX:     AppXCatalog(),
		Software: CuratedSoftwareCatalog(),
	}

	// 预置几项开发者常见已优化状态，让演示界面既有“已优化”又有“可一键优化”的真实对比
	_ = b.ApplyRegOps([]RegOp{
		{Root: "HKCU", Path: `Software\Classes\CLSID\{86ca1aa0-34aa-4e8b-a509-50c905bae2a2}\InprocServer32`, Name: "", Kind: RegSZ, StringValue: ""},
		{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "HideFileExt", Kind: RegDWORD, DWORDValue: 0},
		{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "LaunchTo", Kind: RegDWORD, DWORDValue: 1},
		{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced\TaskbarDeveloperSettings`, Name: "TaskbarEndTask", Kind: RegDWORD, DWORDValue: 1},
		{Root: "HKLM", Path: `SYSTEM\CurrentControlSet\Control\FileSystem`, Name: "LongPathsEnabled", Kind: RegDWORD, DWORDValue: 1},
		{Root: "HKLM", Path: `SOFTWARE\Microsoft\Windows\CurrentVersion\AppModelUnlock`, Name: "AllowDevelopmentWithoutDevLicense", Kind: RegDWORD, DWORDValue: 1},
	})

	installedAppX := map[string]string{
		"clipchamp": "3.1.12020.0", "bing_news": "4.55.62231.0", "bing_weather": "4.54.63007.0",
		"solitaire": "4.20.9120.0", "feedback_hub": "1.2405.21481.0", "outlook_new": "1.2025.319.100",
		"teams_personal": "25060.205.3499.6849", "phone_link": "1.25021.65.0", "xbox_app": "2503.1001.14.0",
		"ms_store": "22502.1401.11.0",
	}
	for i := range b.AppX {
		if ver, ok := installedAppX[b.AppX[i].ID]; ok {
			b.AppX[i].Installed = true
			b.AppX[i].Version = ver
			b.AppX[i].PackageFullName = b.AppX[i].PackagePattern + "_" + ver + "_x64"
		}
	}

	installedSW := map[string]string{
		"vcredist": "14.42.34438.0", "powertoys": "0.89.0", "everything": "1.4.1.1026",
		"vscode": "1.99.2", "git": "2.49.0", "wt": "1.22.10731.0", "wechat": "4.0.3.22",
	}
	for i := range b.Software {
		if ver, ok := installedSW[b.Software[i].ID]; ok {
			b.Software[i].Installed = true
			b.Software[i].Version = ver
		}
	}

	return b
}

func memKeyID(root, path string) string {
	return strings.ToUpper(strings.TrimSpace(root)) + `\` + strings.ToLower(strings.Trim(strings.TrimSpace(path), `\`))
}

func memValID(root, path, name string) string {
	return memKeyID(root, path) + "|" + strings.ToLower(strings.TrimSpace(name))
}

func (m *MemoryBackend) ProbeSystem(_ context.Context) (SystemOverview, []AppXApp, []CuratedSoftware, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sys := m.System
	sys.ScannedAt = time.Now()
	if m.isDemo {
		if sys.IsWin11 {
			sys.OSName = i18n.Lookup("t_wintweak_demo_os_name", "Windows 11 专业版")
		}
		sys.DefenderStatusLabel = i18n.Lookup("t_wintweak_status_defender_rt_tamper", "运行中 · 实时保护与篡改防护已开启")
	}
	if m.Specials["ucpd"] == "disabled" {
		sys.UCPDServiceDisabled = true
		sys.UCPDTaskDisabled = true
		sys.UCPDStatusLabel = i18n.Lookup("t_wintweak_status_ucpd_disabled_unlocked", "已禁用（已解除注册表修改锁定）")
	} else {
		sys.UCPDServiceDisabled = false
		sys.UCPDTaskDisabled = false
		sys.UCPDStatusLabel = i18n.Lookup("t_wintweak_status_ucpd_enabled_default", "已启用（系统默认保护中）")
	}
	appx := make([]AppXApp, len(m.AppX))
	for i, a := range m.AppX {
		appx[i] = LocalizeAppXApp(a)
	}
	sw := make([]CuratedSoftware, len(m.Software))
	for i, item := range m.Software {
		sw[i] = LocalizeCuratedSoftware(item)
	}
	return sys, appx, sw, nil
}

func (m *MemoryBackend) ReadRegValue(root, path, name string) (RegSnapshotValue, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := memKeyID(root, path)
	vk := memValID(root, path, name)
	if v, ok := m.Values[vk]; ok {
		out := v
		out.KeyExisted = true
		out.ValExisted = true
		if len(v.BinaryValue) > 0 {
			out.BinaryValue = append([]byte(nil), v.BinaryValue...)
		}
		return out, nil
	}
	return RegSnapshotValue{
		Root:       strings.ToUpper(root),
		Path:       path,
		Name:       name,
		KeyExisted: m.Keys[k],
		ValExisted: false,
	}, nil
}

func (m *MemoryBackend) RegKeyExists(root, path string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Keys[memKeyID(root, path)], nil
}

func (m *MemoryBackend) ApplyRegOps(ops []RegOp) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.applyRegOpsLocked(ops)
}

func (m *MemoryBackend) applyRegOpsLocked(ops []RegOp) error {
	for _, op := range ops {
		k := memKeyID(op.Root, op.Path)
		switch op.Kind {
		case RegDeleteKey:
			prefix := k + `\`
			for existing := range m.Keys {
				if existing == k || strings.HasPrefix(existing, prefix) {
					delete(m.Keys, existing)
				}
			}
			for vk := range m.Values {
				if strings.HasPrefix(vk, k+"|") || strings.HasPrefix(vk, prefix) {
					delete(m.Values, vk)
				}
			}
		case RegDeleteValue:
			delete(m.Values, memValID(op.Root, op.Path, op.Name))
		case RegCreateKey:
			m.markRegKeyParentsLocked(op.Root, op.Path)
		default:
			m.markRegKeyParentsLocked(op.Root, op.Path)
			snap := RegSnapshotValue{
				Root:        strings.ToUpper(op.Root),
				Path:        op.Path,
				Name:        op.Name,
				KeyExisted:  true,
				ValExisted:  true,
				Kind:        op.Kind,
				DWORDValue:  op.DWORDValue,
				StringValue: op.StringValue,
				RawType:     op.RawType,
			}
			if len(op.BinaryValue) > 0 {
				snap.BinaryValue = append([]byte(nil), op.BinaryValue...)
			}
			m.Values[memValID(op.Root, op.Path, op.Name)] = snap
		}
	}
	return nil
}

func (m *MemoryBackend) markRegKeyParentsLocked(root, path string) {
	for path != "" {
		m.Keys[memKeyID(root, path)] = true
		path = strings.TrimRight(path, `\`)
		index := strings.LastIndex(path, `\`)
		if index < 0 {
			break
		}
		path = path[:index]
	}
}

func (m *MemoryBackend) RestoreRegSnapshots(snaps []RegSnapshotValue) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.restoreSnapsLocked(snaps)
}

func (m *MemoryBackend) restoreSnapsLocked(snaps []RegSnapshotValue) error {
	for _, rs := range snaps {
		k := memKeyID(rs.Root, rs.Path)
		vk := memValID(rs.Root, rs.Path, rs.Name)
		if !rs.ValExisted {
			delete(m.Values, vk)
			continue
		}
		m.Keys[k] = true
		copied := rs
		if len(rs.BinaryValue) > 0 {
			copied.BinaryValue = append([]byte(nil), rs.BinaryValue...)
		}
		m.Values[vk] = copied
	}
	return nil
}

func (m *MemoryBackend) ReadSpecial(_ context.Context, specialID string, _ SystemOverview) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if v, ok := m.Specials[specialID]; ok {
		return v, true, nil
	}
	return "", true, nil
}

func (m *MemoryBackend) ApplySpecial(_ context.Context, specialID, value string, _ SystemOverview) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Specials == nil {
		m.Specials = map[string]string{}
	}
	m.Specials[specialID] = value
	return nil
}

func (m *MemoryBackend) ApplyElevatedBatch(_ context.Context, regOps []RegOp, restoreSnaps []RegSnapshotValue, specials []SpecialApplyItem, _ SystemOverview) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ElevatedLog++
	if err := m.restoreSnapsLocked(restoreSnaps); err != nil {
		return err
	}
	if err := m.applyRegOpsLocked(regOps); err != nil {
		return err
	}
	if m.Specials == nil {
		m.Specials = map[string]string{}
	}
	for _, sp := range specials {
		m.Specials[sp.SpecialID] = sp.Value
	}
	return nil
}

func (m *MemoryBackend) NotifyShellChanged() {
	m.mu.Lock()
	m.Notified++
	m.mu.Unlock()
}

func (m *MemoryBackend) RestartExplorer(_ context.Context) error  { return nil }
func (m *MemoryBackend) FlushDNSCache(_ context.Context) error    { return nil }
func (m *MemoryBackend) RefreshIconCache(_ context.Context) error { return nil }
func (m *MemoryBackend) LaunchQuickTool(_ QuickTool) error        { return nil }
func (m *MemoryBackend) OpenHostsFile() error                     { return nil }
func (m *MemoryBackend) RelaunchAsAdmin() error                   { return nil }
func (m *MemoryBackend) CreateRestorePoint(_ context.Context, _ string) error {
	m.mu.Lock()
	m.ElevatedLog++
	m.mu.Unlock()
	return nil
}

// SnapshotEntry 描述已落盘的 Windows 调优快照摘要，供界面列表展示与一键回退
type SnapshotEntry struct {
	Meta        appcfg.SnapshotMeta
	ActionTitle string
	ChangeCount int
	DiffPreview string
	SystemBuild string
}

// ListTweakSnapshots 按最新在前列出历史 Win11 调优快照（包含永久初始 baseline 备份）
func ListTweakSnapshots(snapDir string) []SnapshotEntry {
	snaps, err := appcfg.ListSnapshots(snapDir, "win11_tweak", SnapshotBucketTargetPath)
	if err != nil || len(snaps) == 0 {
		return nil
	}
	out := make([]SnapshotEntry, 0, len(snaps))
	for _, sm := range snaps {
		entry := SnapshotEntry{
			Meta:        sm,
			ActionTitle: filepath.Base(sm.SnapPath),
		}
		if raw, err := os.ReadFile(sm.SnapPath); err == nil {
			var p SnapshotPayload
			if json.Unmarshal(raw, &p) == nil {
				if p.ActionTitle != "" {
					entry.ActionTitle = p.ActionTitle
				}
				entry.ChangeCount = len(p.Changes)
				entry.DiffPreview = BuildSnapshotDiff(p.Changes)
				entry.SystemBuild = p.SystemBuild
			}
		}
		if sm.IsBaseline {
			entry.ActionTitle = i18n.Lookup("t_wintweak_snapshot_baseline_title", "初始默认 Baseline（首次修改前自动留档）")
		}
		out = append(out, entry)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Meta.IsBaseline != out[j].Meta.IsBaseline {
			return !out[i].Meta.IsBaseline
		}
		return out[i].Meta.CreatedAt.After(out[j].Meta.CreatedAt)
	})
	return out
}

// IsWindowsRuntime 指示当前是否运行在 Windows 宿主平台
func IsWindowsRuntime() bool {
	return runtime.GOOS == "windows"
}
