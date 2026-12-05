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

func (s *Service) probeSpec(ctx context.Context, spec TweakSpec, sys SystemOverview) TweakState {
	st := TweakState{
		SpecID:    spec.ID,
		Supported: true,
	}
	if spec.MinBuild > 0 && sys.BuildNumber > 0 && sys.BuildNumber < spec.MinBuild {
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
		SchemaVersion: 1,
		CreatedAt:     time.Now().UTC(),
		ActionTitle:   actionTitle,
		SystemBuild:   sys.FullBuild,
		Changes:       make([]SnapshotChange, 0, len(active)),
		SpecialBefore: map[string]string{},
	}

	seenReg := map[string]bool{}
	var userRegOps []RegOp
	var machineRegOps []RegOp
	var specials []SpecialApplyItem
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
			specials = append(specials, SpecialApplyItem{
				SpecialID: spec.SpecialID,
				Value:     ch.AfterValue,
			})
			continue
		}

		ops := spec.ApplyOps[ch.AfterValue]
		for _, op := range ops {
			if op.Kind != RegDeleteKey {
				rk := strings.ToUpper(op.Root) + `\` + strings.ToLower(op.Path) + "|" + strings.ToLower(op.Name)
				if !seenReg[rk] {
					seenReg[rk] = true
					if prev, err := s.backend.ReadRegValue(op.Root, op.Path, op.Name); err == nil {
						snapPayload.RegSnapshots = append(snapPayload.RegSnapshots, prev)
					} else {
						snapPayload.RegSnapshots = append(snapPayload.RegSnapshots, RegSnapshotValue{
							Root: op.Root, Path: op.Path, Name: op.Name,
						})
					}
				}
			}
			if strings.EqualFold(op.Root, "HKLM") {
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

	// 3. 按当前权限安全分流执行：用户态直写；系统级在非管理员时走单次 UAC 提权执行
	if len(userRegOps) > 0 {
		if err := s.backend.ApplyRegOps(userRegOps); err != nil {
			return res, i18n.NewError("t_wintweak_err_apply_user_reg", "应用用户级注册表设置失败", nil, err)
		}
	}
	if len(machineRegOps) > 0 || len(specials) > 0 {
		if needsAdmin && !sys.IsAdmin {
			res.UsedElevation = true
			if err := s.backend.ApplyElevatedBatch(ctx, machineRegOps, nil, specials, sys); err != nil {
				return res, err
			}
		} else {
			if len(machineRegOps) > 0 {
				if err := s.backend.ApplyRegOps(machineRegOps); err != nil {
					return res, i18n.NewError("t_wintweak_err_apply_machine_reg", "应用系统级注册表设置失败", nil, err)
				}
			}
			for _, sp := range specials {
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
	if len(payload.Changes) == 0 && len(payload.RegSnapshots) == 0 {
		return ApplyResult{}, i18n.NewError("t_wintweak_err_snapshot_empty", "快照内容为空，无法回退", nil, nil)
	}

	// 回退前先对当前状态拍一份安全快照，保证回退本身同样可撤销
	curStates := s.Scan(ctx).States
	preItems := make([]PresetItem, 0, len(payload.Changes))
	for _, ch := range payload.Changes {
		preItems = append(preItems, PresetItem{SpecID: ch.SpecID, Value: ch.BeforeValue})
	}
	preSnapTitle := i18n.Lookupf("t_wintweak_rollback_pre_backup_title", "回退前保护快照: {title}", i18n.Args{"title": payload.ActionTitle})
	preSnapPayload := s.captureCurrentForRollback(sys, curStates, preSnapTitle, payload)
	preMeta, err := saveWinTweakSnapshot(s.snapDir, preSnapPayload, s.maxKeep)
	if err != nil {
		return ApplyResult{}, i18n.NewError("t_wintweak_err_pre_backup_failed", "回退前保护备份失败（已中止还原）", nil, err)
	}

	var userRestoreSnaps []RegSnapshotValue
	var machineRestoreSnaps []RegSnapshotValue
	var userRegOps []RegOp
	var machineRegOps []RegOp
	var specials []SpecialApplyItem
	needsAdmin := false
	res := ApplyResult{
		ActionTitle:  i18n.Lookupf("t_wintweak_rollback_action_title", "回退: {title}", i18n.Args{"title": payload.ActionTitle}),
		SnapshotPath: preMeta.SnapPath,
	}

	// 1. 精确还原原始注册表快照（覆盖普通 DWORD / SZ / Binary / 删除新建键）
	for _, rs := range payload.RegSnapshots {
		if strings.EqualFold(rs.Root, "HKLM") {
			machineRestoreSnaps = append(machineRestoreSnaps, rs)
			needsAdmin = true
		} else {
			userRestoreSnaps = append(userRestoreSnaps, rs)
		}
	}

	// 2. 还原 CLSID 删除类项与 SpecialID 项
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
			specials = append(specials, SpecialApplyItem{
				SpecialID: spec.SpecialID,
				Value:     restoreVal,
			})
			continue
		}
		// 对包含键级创建/删除的项（如经典右键 CLSID），应用回退目标值对应的 Op
		if spec.Detect != nil && spec.Detect.CheckKey {
			for _, op := range spec.ApplyOps[ch.BeforeValue] {
				if strings.EqualFold(op.Root, "HKLM") {
					machineRegOps = append(machineRegOps, op)
					needsAdmin = true
				} else {
					userRegOps = append(userRegOps, op)
				}
			}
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

	if len(machineRestoreSnaps) > 0 || len(machineRegOps) > 0 || len(specials) > 0 {
		if needsAdmin && !sys.IsAdmin {
			res.UsedElevation = true
			if err := s.backend.ApplyElevatedBatch(ctx, machineRegOps, machineRestoreSnaps, specials, sys); err != nil {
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
			for _, sp := range specials {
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

func (s *Service) captureCurrentForRollback(sys SystemOverview, curStates map[string]TweakState, title string, target SnapshotPayload) SnapshotPayload {
	pre := SnapshotPayload{
		SchemaVersion: 1,
		CreatedAt:     time.Now().UTC(),
		ActionTitle:   title,
		SystemBuild:   sys.FullBuild,
		SpecialBefore: map[string]string{},
	}
	for _, rs := range target.RegSnapshots {
		if cur, err := s.backend.ReadRegValue(rs.Root, rs.Path, rs.Name); err == nil {
			pre.RegSnapshots = append(pre.RegSnapshots, cur)
		} else {
			pre.RegSnapshots = append(pre.RegSnapshots, RegSnapshotValue{Root: rs.Root, Path: rs.Path, Name: rs.Name})
		}
	}
	for _, ch := range target.Changes {
		spec, ok := FindSpec(ch.SpecID)
		if !ok {
			continue
		}
		curVal := spec.DefaultValue
		if st, exists := curStates[spec.ID]; exists && st.CurrentValue != "" {
			curVal = st.CurrentValue
		}
		if spec.SpecialID != "" {
			pre.SpecialBefore[spec.SpecialID] = curVal
		}
		pre.Changes = append(pre.Changes, SnapshotChange{
			SpecID:      spec.ID,
			Title:       spec.Title,
			BeforeValue: curVal,
			BeforeLabel: spec.OptionLabel(curVal),
			AfterValue:  ch.BeforeValue,
			AfterLabel:  ch.BeforeLabel,
			Scope:       spec.Scope,
			Effect:      spec.Effect,
		})
	}
	return pre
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
			OSName:              i18n.Lookup("t_wintweak_demo_os_name", "Windows 11 专业版"),
			DisplayVersion:      "24H2",
			BuildNumber:         26100,
			FullBuild:           "26100.3775",
			Arch:                "amd64",
			IsWin11:             true,
			IsAdmin:             false,
			CPU:                 "AMD Ryzen 9 9950X 16-Core Processor",
			MemoryTotalGB:       64.0,
			GPU:                 "NVIDIA GeForce RTX 4090 (24 GB)",
			DiskSummary:         "NVMe SSD 2.0 TB + 4.0 TB",
			UCPDServiceDisabled: false,
			UCPDTaskDisabled:    false,
			UCPDStatusLabel:     i18n.Lookup("t_wintweak_status_ucpd_enabled_24h2", "已启用（24H2 默认保护中）"),
			DefenderPresent:     true,
			DefenderRunning:     true,
			DefenderRealtime:    true,
			DefenderTamper:      true,
			DefenderStatusLabel: i18n.Lookup("t_wintweak_status_defender_rt_tamper", "运行中 · 实时保护与篡改防护已开启"),
			WinGetAvailable:     true,
			WinGetVersion:       "v1.10.340",
			PowerShellPath:      `C:\Program Files\PowerShell\7\pwsh.exe`,
			ScannedAt:           time.Now(),
			ElapsedMs:           142,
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
			m.Keys[k] = true
		default:
			m.Keys[k] = true
			snap := RegSnapshotValue{
				Root:        strings.ToUpper(op.Root),
				Path:        op.Path,
				Name:        op.Name,
				KeyExisted:  true,
				ValExisted:  true,
				Kind:        op.Kind,
				DWORDValue:  op.DWORDValue,
				StringValue: op.StringValue,
			}
			if len(op.BinaryValue) > 0 {
				snap.BinaryValue = append([]byte(nil), op.BinaryValue...)
			}
			m.Values[memValID(op.Root, op.Path, op.Name)] = snap
		}
	}
	return nil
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
