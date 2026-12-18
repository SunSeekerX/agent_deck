package updater

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	managedFilesManifestName = ".agent_deck_files.json"
	updatePreviousDirName    = ".update_previous"
	updateStateFileName      = "state.json"
	updateStartedLockName    = "started.lock"
	updateHealthyMarkerName  = "healthy.ok"
	stageOwnerMarkerName     = ".agent_deck_update_stage.json"
	stageOwnerMarkerValue    = "agent_deck_updater"
	rolledBackStateRelPath   = "state/updater_rolled_back.json"

	updatePhaseApplying     = "applying"
	updatePhasePendingStart = "pending_start"
	updatePhaseRollingBack  = "rolling_back"
	updatePhaseRolledBack   = "rolled_back"

	handoffStateWaiting   = "waiting"
	handoffStateCommitted = "committed"
	handoffStateCanceled  = "canceled"

	handoffHelperStateReady   = "ready"
	handoffHelperStateLocked  = "locked"
	handoffHelperStateAborted = "aborted"
	handoffHelperStateExpired = "expired"
)

// ErrUpdateLockTimeout 表示启动阶段等待正在进行的目录原地热替换互斥锁超时。
var ErrUpdateLockTimeout = errors.New("timed out waiting for active update lock")

// ErrElevatedHandoffUnavailable 表示待交接的后台更新助手已超时、中止或退出，无法安全完成交接。
var ErrElevatedHandoffUnavailable = errors.New("update helper is no longer available to accept commit")

// StartCheckAction 表示启动健康看门狗检查后 main() 应采取的动作。
type StartCheckAction int

const (
	// StartActionContinue 表示无需回滚（或已确认健康 / 新版正常首启），可以安全继续初始化数据库与 UI。
	StartActionContinue StartCheckAction = iota
	// StartActionRelaunched 表示已成功原子回滚并重新拉起旧版进程，当前进程应直接安静退出。
	StartActionRelaunched
	// StartActionAbort 表示恢复失败或回滚后自动重拉失败；严禁继续开库或无锁运行，应提示用户并中止启动。
	StartActionAbort
)

// StartCheckResult 描述 CheckUpdatedStart 的明确结果（不再把错误与正常启动混同）。
type StartCheckResult struct {
	Action          StartCheckAction
	RestoredVersion string
	Err             error
}

// PostPrimaryAction 表示赢得单实例锁后二次核验目录更新锁的结果。
type PostPrimaryAction int

const (
	// PostPrimaryProceed 表示当前无更新进行且原位主程序未变，可安全进入健康检查并开库。
	PostPrimaryProceed PostPrimaryAction = iota
	// PostPrimaryForwarded 表示更新已完成且原位主程序已替换为新版，已转发启动新版，当前旧进程应安静退出。
	PostPrimaryForwarded
	// PostPrimaryRetryPrimary 表示更新锁曾被占用（现已释放）但原位主程序未变，应重新竞争单实例锁。
	PostPrimaryRetryPrimary
)

type managedFilesManifest struct {
	Version string   `json:"version"`
	Files   []string `json:"files"`
}

type stageOwnerMarker struct {
	Owner     string `json:"owner"`
	Version   string `json:"version"`
	CreatedAt string `json:"createdAt"`
}

type healthReceipt struct {
	TxID    string `json:"txId,omitempty"`
	AppDir  string `json:"appDir,omitempty"`
	Version string `json:"version"`
	Status  string `json:"status"`
	At      string `json:"at"`
}

type elevatedHandoffRecord struct {
	State string `json:"state"` // waiting | committed | canceled
	At    string `json:"at"`
}

type elevatedHandoffHelperRecord struct {
	HelperPID int    `json:"helperPid"`
	HelperExe string `json:"helperExe,omitempty"`
	State     string `json:"state"` // ready | locked | aborted | expired
	At        string `json:"at"`
}

type updateRollbackState struct {
	TxID              string            `json:"txId,omitempty"`
	AppDir            string            `json:"appDir,omitempty"`
	Phase             string            `json:"phase"` // applying | pending_start | rolling_back | rolled_back
	FromVersion       string            `json:"fromVersion"`
	ToVersion         string            `json:"toVersion"`
	Started           bool              `json:"started"`
	HealthReceiptPath string            `json:"healthReceiptPath,omitempty"`
	PlannedReplace    []string          `json:"plannedReplace,omitempty"`
	PlannedAdd        []string          `json:"plannedAdd,omitempty"`
	PlannedRemove     []string          `json:"plannedRemove,omitempty"`
	Replaced          []string          `json:"replaced,omitempty"`
	Added             []string          `json:"added,omitempty"`
	Removed           []string          `json:"removed,omitempty"`
	Restored          []string          `json:"restored,omitempty"`
	BackupDigests     map[string]string `json:"backupDigests,omitempty"`
	UpdatedAt         string            `json:"updatedAt"`
}

// RolledBackNotice 描述一次自动防砖回滚后的用户提示记录。
type RolledBackNotice struct {
	RolledBackVersion string `json:"rolledBackVersion"`
	RestoredVersion   string `json:"restoredVersion"`
	At                string `json:"at"`
	Notified          bool   `json:"notified"`
}

// InPlaceResult 描述一次纯 Go 文件级原地热替换的执行摘要。
type InPlaceResult struct {
	SkippedUnchanged int
	ReplacedFiles    int
	AddedFiles       int
	RemovedFiles     int
	RegistryUpdated  bool
}

// InPlaceOptions 控制原地热替换的高级选项（提权模式强制拷贝剥离源 ACL、继承受保护父目录 ACL、复用已持锁、绑定事务回执）。
type InPlaceOptions struct {
	ForceCopyStage    bool
	ResetInheritedACL bool
	DataDir           string
	HealthReceiptPath string
	PreAcquiredLock   *UpdateLock
	DisableApplyGuard bool
}

// LocalApplyOptions 描述可写目录在父进程退出后由独立旧版副本助手执行单步零空窗原位替换的参数。
type LocalApplyOptions struct {
	StagedAppDir    string
	TargetAppDir    string
	FromVersion     string
	ToVersion       string
	DataDir         string
	LogPath         string
	RelaunchExe     string
	RelaunchWorkDir string
	LaunchArgs      []string
	ParentPID       int
	HandoffFile     string
}

// ElevatedApplyOptions 描述只读目录通过原生 UAC 提权执行原位热替换并降权重启的完整安全参数。
// 为杜绝 TOCTOU，提权助手严禁接收普通用户已解压目录，仅接收原始归档文件并自带 SHA256 与 Ed25519 签名，
// 由提权助手复制到仅管理员可写的私有临时目录、重新校验摘要与签名后自行解压/还原再安装。
type ElevatedApplyOptions struct {
	ArchivePath     string // 原始 .zip 或 .delta 文件路径
	ArchiveKind     string // portable | delta
	ExpectedSHA256  string
	SignatureB64    string
	TargetAppDir    string
	FromVersion     string
	ToVersion       string
	DataDir         string
	LogPath         string
	RelaunchExe     string
	RelaunchWorkDir string
	LaunchArgs      []string
	ParentPID       int
	HandoffFile     string
}

// ElevatedInstallerOptions 描述只读目录仅安装包可用时，通过原生 UAC 提权执行静默安装到原目录并降权重启的安全参数。
type ElevatedInstallerOptions struct {
	InstallerPath   string
	ExpectedSHA256  string
	SignatureB64    string
	ToVersion       string
	TargetAppDir    string
	DataDir         string
	LogPath         string
	RelaunchExe     string
	RelaunchWorkDir string
	LaunchArgs      []string
	ParentPID       int
	HandoffFile     string
}

var healthyWatchdog struct {
	mu          sync.Mutex
	lock        *os.File
	appDir      string
	version     string
	txID        string
	receiptPath string
}

var activeElevatedHandoff struct {
	mu          sync.Mutex
	handoffFile string
	createdAt   time.Time
}

func handoffHelperPath(handoffFile string) string {
	return strings.TrimSpace(handoffFile) + ".helper"
}

// PrepareElevatedHandoff 创建一次更新助手两阶段交接文件（初始态 waiting），并登记为当前活动交接任务。
func PrepareElevatedHandoff(stateDir string) (string, error) {
	base := filepath.Clean(strings.TrimSpace(stateDir))
	if base == "" {
		base = os.TempDir()
	}
	dir := filepath.Join(base, "state")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	var rnd [8]byte
	_, _ = rand.Read(rnd[:])
	p := filepath.Join(dir, fmt.Sprintf("elevated_handoff_%d_%s.json", os.Getpid(), hex.EncodeToString(rnd[:])))
	if err := writeElevatedHandoffState(p, handoffStateWaiting); err != nil {
		return "", err
	}
	activeElevatedHandoff.mu.Lock()
	activeElevatedHandoff.handoffFile = p
	activeElevatedHandoff.createdAt = time.Now()
	activeElevatedHandoff.mu.Unlock()
	return p, nil
}

// IsElevatedHandoffAlive 检查当前登记的更新助手是否仍存活等待交接（检测超时退出、异常终止或已中止）。
func IsElevatedHandoffAlive() bool {
	activeElevatedHandoff.mu.Lock()
	p := activeElevatedHandoff.handoffFile
	createdAt := activeElevatedHandoff.createdAt
	activeElevatedHandoff.mu.Unlock()
	if strings.TrimSpace(p) == "" {
		return false
	}
	if _, err := os.Stat(p); err != nil {
		return false
	}
	rec, ok := readElevatedHandoffHelper(p)
	if !ok {
		// 助手刚由 ShellExecute / exec 拉起，给予短暂启动宽限窗口
		return time.Since(createdAt) < 12*time.Second
	}
	if rec.State == handoffHelperStateExpired || rec.State == handoffHelperStateAborted {
		return false
	}
	if rec.HelperPID > 0 {
		if exited, _ := pollProcessExit(rec.HelperPID, 1*time.Millisecond); exited {
			return false
		}
	}
	return true
}

// CommitElevatedHandoff 写入 committed 提交标记并严格返回写盘错误；
// 写盘失败或助手已不可用时绝不清空待提交状态或静默吞错。
func CommitElevatedHandoff() error {
	activeElevatedHandoff.mu.Lock()
	p := activeElevatedHandoff.handoffFile
	activeElevatedHandoff.mu.Unlock()
	if strings.TrimSpace(p) == "" {
		return nil
	}
	if rec, ok := readElevatedHandoffHelper(p); ok {
		if rec.State == handoffHelperStateExpired || rec.State == handoffHelperStateAborted {
			return fmt.Errorf("%w: helper state is %s", ErrElevatedHandoffUnavailable, rec.State)
		}
		if rec.HelperPID > 0 {
			if exited, _ := pollProcessExit(rec.HelperPID, 1*time.Millisecond); exited {
				return fmt.Errorf("%w: helper process %d already exited", ErrElevatedHandoffUnavailable, rec.HelperPID)
			}
		}
	}
	if err := writeElevatedHandoffState(p, handoffStateCommitted); err != nil {
		return fmt.Errorf("write update handoff commit: %w", err)
	}
	activeElevatedHandoff.mu.Lock()
	if activeElevatedHandoff.handoffFile == p {
		activeElevatedHandoff.handoffFile = ""
	}
	activeElevatedHandoff.mu.Unlock()
	return nil
}

// CommitElevatedHandoffAndWaitLock 在父进程释放单实例锁之前提交交接，并等待后台更新助手先取得目录更新锁（state="locked"），
// 消除“父进程释放单实例锁 -> 助手尚未获取更新锁”之间新旧实例抢跑空窗。
func CommitElevatedHandoffAndWaitLock(timeout time.Duration) error {
	activeElevatedHandoff.mu.Lock()
	p := activeElevatedHandoff.handoffFile
	activeElevatedHandoff.mu.Unlock()
	if strings.TrimSpace(p) == "" {
		return nil
	}
	if rec, ok := readElevatedHandoffHelper(p); ok {
		if rec.State == handoffHelperStateExpired || rec.State == handoffHelperStateAborted {
			return fmt.Errorf("%w: helper state is %s", ErrElevatedHandoffUnavailable, rec.State)
		}
		if rec.HelperPID > 0 {
			if exited, _ := pollProcessExit(rec.HelperPID, 1*time.Millisecond); exited {
				return fmt.Errorf("%w: helper process %d already exited", ErrElevatedHandoffUnavailable, rec.HelperPID)
			}
		}
	}
	if err := writeElevatedHandoffState(p, handoffStateCommitted); err != nil {
		return fmt.Errorf("write update handoff commit: %w", err)
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		rec, ok := readElevatedHandoffHelper(p)
		if ok {
			switch rec.State {
			case handoffHelperStateLocked:
				activeElevatedHandoff.mu.Lock()
				if activeElevatedHandoff.handoffFile == p {
					activeElevatedHandoff.handoffFile = ""
				}
				activeElevatedHandoff.mu.Unlock()
				return nil
			case handoffHelperStateAborted, handoffHelperStateExpired:
				return fmt.Errorf("%w: helper reported %s before locking", ErrElevatedHandoffUnavailable, rec.State)
			}
			if rec.HelperPID > 0 {
				if exited, _ := pollProcessExit(rec.HelperPID, 25*time.Millisecond); exited {
					if rec2, ok2 := readElevatedHandoffHelper(p); ok2 && rec2.State == handoffHelperStateLocked {
						activeElevatedHandoff.mu.Lock()
						if activeElevatedHandoff.handoffFile == p {
							activeElevatedHandoff.handoffFile = ""
						}
						activeElevatedHandoff.mu.Unlock()
						return nil
					}
					return fmt.Errorf("%w: helper process %d exited before acquiring update lock", ErrElevatedHandoffUnavailable, rec.HelperPID)
				}
				continue
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	_ = writeElevatedHandoffState(p, handoffStateCanceled)
	return fmt.Errorf("%w: timed out waiting for update helper to acquire directory lock", ErrElevatedHandoffUnavailable)
}

// CancelElevatedHandoff 在用户取消退出（点击「保持打开」或按 Escape）或 UAC 失败时立即中止已拉起的更新助手。
func CancelElevatedHandoff() {
	activeElevatedHandoff.mu.Lock()
	p := activeElevatedHandoff.handoffFile
	activeElevatedHandoff.handoffFile = ""
	activeElevatedHandoff.mu.Unlock()
	if p != "" {
		_ = writeElevatedHandoffState(p, handoffStateCanceled)
	}
}

// HasPendingElevatedHandoff 返回是否存在尚未提交或取消的更新交接任务。
func HasPendingElevatedHandoff() bool {
	activeElevatedHandoff.mu.Lock()
	defer activeElevatedHandoff.mu.Unlock()
	return strings.TrimSpace(activeElevatedHandoff.handoffFile) != ""
}

func writeElevatedHandoffState(path, state string) error {
	raw, err := json.Marshal(elevatedHandoffRecord{State: state, At: time.Now().UTC().Format(time.RFC3339)})
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o600); err != nil {
		return err
	}
	return renameWithRetry(tmp, path)
}

func readElevatedHandoffState(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var rec elevatedHandoffRecord
	if json.Unmarshal(raw, &rec) != nil {
		return ""
	}
	return strings.TrimSpace(rec.State)
}

func writeElevatedHandoffHelper(handoffFile, state string) error {
	if strings.TrimSpace(handoffFile) == "" {
		return nil
	}
	hp := handoffHelperPath(handoffFile)
	helperExe, _ := os.Executable()
	raw, err := json.Marshal(elevatedHandoffHelperRecord{
		HelperPID: os.Getpid(),
		HelperExe: helperExe,
		State:     state,
		At:        time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		return err
	}
	tmp := hp + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o644); err != nil {
		return err
	}
	return renameWithRetry(tmp, hp)
}

func readElevatedHandoffHelper(handoffFile string) (elevatedHandoffHelperRecord, bool) {
	var rec elevatedHandoffHelperRecord
	raw, err := os.ReadFile(handoffHelperPath(handoffFile))
	if err != nil {
		return rec, false
	}
	if json.Unmarshal(raw, &rec) != nil {
		return rec, false
	}
	rec.State = strings.TrimSpace(rec.State)
	return rec, rec.State != ""
}

func waitForParentCommitAndExit(parentPID int, handoffFile string, maxWait time.Duration) error {
	lock, err := waitForParentCommitAcquireLockAndExit(parentPID, handoffFile, "", maxWait)
	if lock != nil {
		lock.Release()
	}
	return err
}

// waitForParentCommitAcquireLockAndExit 执行两阶段提交与零空窗锁交接：
//  1. 助手启动立刻写入 .helper (ready + helperPid)，让父进程可实时感知助手存活；
//  2. 等待父进程写入 committed（若父进程仍在运行，默认容忍长达 30 分钟的用户草稿/终端确认期，取消或父退出则 150ms 内秒退）；
//  3. 收到 committed 后先获取 targetAppDir 目录更新锁再写 .helper (locked) 放行父进程释放单实例锁退出；
//  4. 严格等待父进程完全退出后，持续持有该更新锁返回给调用方，覆盖后续校验、解压与原位替换全过程。
func waitForParentCommitAcquireLockAndExit(parentPID int, handoffFile, targetAppDir string, maxWait time.Duration) (*UpdateLock, error) {
	cleanHandoff := strings.TrimSpace(handoffFile)
	if cleanHandoff == "" {
		return nil, errors.New("missing elevated handoff file")
	}
	_ = writeElevatedHandoffHelper(cleanHandoff, handoffHelperStateReady)
	if maxWait <= 0 {
		if parentPID > 0 {
			maxWait = 30 * time.Minute
		} else {
			maxWait = 90 * time.Second
		}
	}
	deadline := time.Now().Add(maxWait)
	acquireAndConfirmLock := func() (*UpdateLock, error) {
		var lock *UpdateLock
		if strings.TrimSpace(targetAppDir) != "" {
			lctx, lcancel := context.WithTimeout(context.Background(), 20*time.Second)
			stopWatch := make(chan struct{})
			// 在等待获取更新锁期间持续监控 handoffFile，一旦父进程超时写出 canceled 立即中止抢锁！
			go func() {
				ticker := time.NewTicker(30 * time.Millisecond)
				defer ticker.Stop()
				for {
					select {
					case <-stopWatch:
						return
					case <-lctx.Done():
						return
					case <-ticker.C:
						if readElevatedHandoffState(cleanHandoff) == handoffStateCanceled {
							lcancel()
							return
						}
					}
				}
			}()
			var lerr error
			lock, lerr = AcquireUpdateLock(lctx, targetAppDir)
			close(stopWatch)
			lcancel()
			if lerr != nil {
				_ = writeElevatedHandoffHelper(cleanHandoff, handoffHelperStateAborted)
				return nil, fmt.Errorf("acquire update lock before parent exit: %w", lerr)
			}
		}
		// 拿到更新锁后必须立即复核一次：防止父进程恰在抢锁瞬间超时取消并重开旧版！
		if readElevatedHandoffState(cleanHandoff) != handoffStateCommitted {
			if lock != nil {
				lock.Release()
			}
			_ = writeElevatedHandoffHelper(cleanHandoff, handoffHelperStateAborted)
			return nil, errors.New("parent canceled update while helper was acquiring directory lock")
		}
		_ = writeElevatedHandoffHelper(cleanHandoff, handoffHelperStateLocked)
		return lock, nil
	}

	waitParentExitCancelable := func(lock *UpdateLock) error {
		if parentPID <= 0 {
			return nil
		}
		waitEnd := time.Now().Add(30 * time.Second)
		for time.Now().Before(waitEnd) {
			if readElevatedHandoffState(cleanHandoff) == handoffStateCanceled {
				if lock != nil {
					lock.Release()
				}
				_ = writeElevatedHandoffHelper(cleanHandoff, handoffHelperStateAborted)
				return errors.New("parent canceled update while helper was waiting for parent exit")
			}
			if exited, _ := pollProcessExit(parentPID, 50*time.Millisecond); exited {
				if readElevatedHandoffState(cleanHandoff) == handoffStateCanceled {
					if lock != nil {
						lock.Release()
					}
					_ = writeElevatedHandoffHelper(cleanHandoff, handoffHelperStateAborted)
					return errors.New("parent canceled update right before exit")
				}
				return nil
			}
		}
		if lock != nil {
			lock.Release()
		}
		_ = writeElevatedHandoffHelper(cleanHandoff, handoffHelperStateAborted)
		return errors.New("timed out waiting for parent process to exit after commit")
	}

	for time.Now().Before(deadline) {
		st := readElevatedHandoffState(cleanHandoff)
		if st == handoffStateCanceled {
			_ = writeElevatedHandoffHelper(cleanHandoff, handoffHelperStateAborted)
			return nil, errors.New("parent canceled quit before applying update")
		}
		if st == handoffStateCommitted {
			lock, err := acquireAndConfirmLock()
			if err != nil {
				return nil, err
			}
			if err := waitParentExitCancelable(lock); err != nil {
				return nil, err
			}
			return lock, nil
		}
		if parentPID > 0 {
			if exited, _ := pollProcessExit(parentPID, 100*time.Millisecond); exited {
				if readElevatedHandoffState(cleanHandoff) == handoffStateCommitted {
					return acquireAndConfirmLock()
				}
				_ = writeElevatedHandoffHelper(cleanHandoff, handoffHelperStateAborted)
				return nil, errors.New("parent exited without committing update handoff")
			}
		} else {
			time.Sleep(40 * time.Millisecond)
		}
	}
	_ = writeElevatedHandoffHelper(cleanHandoff, handoffHelperStateExpired)
	return nil, errors.New("timed out waiting for parent quit commit")
}

// EnsureOwnedStageDir 创建更新暂存目录并写入显式归属标记，确保后续自动清理绝不误删用户同名目录。
func EnsureOwnedStageDir(stageDir, version string) error {
	clean := filepath.Clean(strings.TrimSpace(stageDir))
	if clean == "" {
		return errors.New("empty stage directory")
	}
	if err := os.MkdirAll(clean, 0o755); err != nil {
		return err
	}
	marker := stageOwnerMarker{
		Owner:     stageOwnerMarkerValue,
		Version:   strings.TrimPrefix(strings.TrimSpace(version), "v"),
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	raw, err := json.MarshalIndent(marker, "", "  ")
	if err != nil {
		return err
	}
	dst := filepath.Join(clean, stageOwnerMarkerName)
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o644); err != nil {
		return err
	}
	return renameWithRetry(tmp, dst)
}

func isOwnedStageDir(dir string) bool {
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return false
	}
	if isWindowsReparsePoint(dir) {
		return false
	}
	raw, err := os.ReadFile(filepath.Join(dir, stageOwnerMarkerName))
	if err != nil {
		return false
	}
	var m stageOwnerMarker
	if json.Unmarshal(raw, &m) != nil {
		return false
	}
	return m.Owner == stageOwnerMarkerValue
}

// PrepareStagedAppFromZip 将已校验的便携 ZIP 解压至 stageRoot/staged_extract 并返回包含 agent_deck.exe 的根目录。
func PrepareStagedAppFromZip(zipPath, stageRoot string) (string, error) {
	return PrepareStagedAppFromZipContext(context.Background(), zipPath, stageRoot, "")
}

// PrepareStagedAppFromZipContext 支持取消感知地解压便携 ZIP，并在提供 expectedVersion 时强制校验 PE 文件版本。
func PrepareStagedAppFromZipContext(ctx context.Context, zipPath, stageRoot, expectedVersion string) (string, error) {
	if err := EnsureOwnedStageDir(stageRoot, expectedVersion); err != nil {
		return "", err
	}
	extractDir := filepath.Join(stageRoot, "staged_extract")
	_ = os.RemoveAll(extractDir)
	if err := extractZipSecureContext(ctx, zipPath, extractDir); err != nil {
		_ = os.RemoveAll(extractDir)
		return "", err
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			_ = os.RemoveAll(extractDir)
			return "", err
		}
	}
	appRoot, err := findExtractedAppRoot(extractDir)
	if err != nil {
		_ = os.RemoveAll(extractDir)
		return "", err
	}
	if strings.TrimSpace(expectedVersion) != "" {
		if verr := VerifyExtractedBinaryVersion(filepath.Join(appRoot, "agent_deck.exe"), expectedVersion); verr != nil {
			_ = os.RemoveAll(extractDir)
			return "", verr
		}
	}
	return appRoot, nil
}

// PrepareStagedAppFromDelta 将已校验的 bsdiff+zstd 增量补丁应用到 currentAppDir，生成完整新版目录 stageRoot/staged_delta。
func PrepareStagedAppFromDelta(deltaPath, fromVer, toVer, currentAppDir, stageRoot string) (string, error) {
	return PrepareStagedAppFromDeltaContext(context.Background(), deltaPath, fromVer, toVer, currentAppDir, stageRoot)
}

// PrepareStagedAppFromDeltaContext 支持取消感知地应用增量补丁，并在还原完成后强制校验主程序 PE 版本。
func PrepareStagedAppFromDeltaContext(ctx context.Context, deltaPath, fromVer, toVer, currentAppDir, stageRoot string) (string, error) {
	if err := EnsureOwnedStageDir(stageRoot, toVer); err != nil {
		return "", err
	}
	f, err := os.Open(deltaPath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	outDir := filepath.Join(stageRoot, "staged_delta")
	_ = os.RemoveAll(outDir)
	if err := ApplyDeltaContext(ctx, f, info.Size(), fromVer, toVer, currentAppDir, outDir); err != nil {
		_ = os.RemoveAll(outDir)
		return "", err
	}
	exeOut := filepath.Join(outDir, "agent_deck.exe")
	if _, err := os.Stat(exeOut); err != nil {
		_ = os.RemoveAll(outDir)
		return "", fmt.Errorf("delta output missing agent_deck.exe: %w", err)
	}
	if verr := VerifyExtractedBinaryVersion(exeOut, toVer); verr != nil {
		_ = os.RemoveAll(outDir)
		return "", verr
	}
	return outDir, nil
}

// CanWriteAppDir 探测当前进程对程序目录是否具备实际写入与改名权限（区分用户目录与只读 Program Files）。
func CanWriteAppDir(appDir string) bool {
	cleaned := strings.TrimSpace(appDir)
	if cleaned == "" {
		return false
	}
	probe, err := os.CreateTemp(cleaned, ".agent_deck_write_probe_*")
	if err != nil {
		return false
	}
	name := probe.Name()
	_ = probe.Close()
	_ = os.Remove(name)
	return true
}

// ApplyInPlace 执行纯 Go 文件级原地原子热替换（默认配置包装，兼容既有调用方）。
func ApplyInPlace(stageAppDir, targetAppDir, fromVer, toVer, logPath string) (InPlaceResult, error) {
	return ApplyInPlaceWithOptions(stageAppDir, targetAppDir, fromVer, toVer, logPath, InPlaceOptions{})
}

// ApplyInPlaceWithOptions 执行两阶段同卷预暂存 + WAL 预写事务日志的纯 Go 文件级原地原子热替换：
//   - 若目标目录存在未恢复/未健康确认的旧 WAL 事务，严禁覆盖 .update_previous，而是先原子还原唯一健康旧版基线；
//   - Phase 0：只读比对 SHA256，强校验新版 PE 版本，先将所有待变更/新增文件写入目标同物理卷隐藏目录（提权模式强制拷贝）；
//   - Phase 1：创建 .update_previous 并立即写入 WAL state.json (phase="applying")，写入失败直接中止；
//   - Phase 2：非主 EXE 文件优先用 Win32 ReplaceFileW 单步内核级零空窗替换；主 EXE 排最后且在移走旧文件后立即入队 replaced 并短超时切换，
//     任何回滚失败绝不删除 .update_previous；落位后按需重置 DACL 以继承受保护父目录 ACL；
//   - Phase 3：提交 .agent_deck_files.json 与 state.json (phase="pending_start")，失败必须回滚绝不吞错。
func ApplyInPlaceWithOptions(stageAppDir, targetAppDir, fromVer, toVer, logPath string, opts InPlaceOptions) (InPlaceResult, error) {
	var res InPlaceResult
	fromNorm := strings.TrimPrefix(strings.TrimSpace(fromVer), "v")
	toNorm := strings.TrimPrefix(strings.TrimSpace(toVer), "v")
	targetAppDir = filepath.Clean(targetAppDir)
	stageAppDir = filepath.Clean(stageAppDir)

	logStep := func(format string, args ...any) {
		appendUpdaterLog(logPath, format, args...)
	}

	var lock *UpdateLock
	if opts.PreAcquiredLock == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		var err error
		lock, err = AcquireUpdateLock(ctx, targetAppDir)
		if err != nil {
			logStep("acquire update lock failed: %v", err)
			return res, fmt.Errorf("acquire update lock: %w", err)
		}
		defer lock.Release()
	}

	logStep("begin in-place update v%s -> v%s target=%s", fromNorm, toNorm, targetAppDir)

	// 0. 严格检验既有 .update_previous WAL 状态：
	//    - 若 WAL 损坏、不可读或存在无 state.json 的孤儿未确认备份，必须直接拒绝且绝不删除备份；
	//    - 若存在未完成（applying）或未健康确认的旧事务，先原子还原健康旧版基线再继续重试，绝不覆盖唯一健康备份！
	prevDir := filepath.Join(targetAppDir, updatePreviousDirName)
	stPrev, hasPrev, prevErr := inspectRollbackDir(prevDir)
	if prevErr != nil {
		logStep("refusing to overwrite unreadable/corrupted previous update backup: %v", prevErr)
		return res, fmt.Errorf("cannot overwrite unreadable or corrupted previous update backup: %w", prevErr)
	}
	if hasPrev {
		if !isUpdateConfirmedHealthy(targetAppDir, prevDir, opts.DataDir, stPrev) {
			logStep("found unconfirmed/incomplete previous update transaction (phase=%s tx=%s v%s->v%s); restoring baseline before retry", stPrev.Phase, stPrev.TxID, stPrev.FromVersion, stPrev.ToVersion)
			if rerr := restoreFromPreviousLocked(targetAppDir, prevDir, stPrev); rerr != nil {
				logStep("failed to restore previous baseline before retry (backup preserved): %v", rerr)
				return res, fmt.Errorf("cannot overwrite unrecovered previous update backup: %w", rerr)
			}
			if strings.TrimSpace(stPrev.FromVersion) != "" {
				fromNorm = strings.TrimPrefix(strings.TrimSpace(stPrev.FromVersion), "v")
			}
		}
	}

	// 1. 收集新版本全部受管文件（排除 data/、portable.flag、内部状态目录）
	newFiles := map[string]string{} // relSlash -> absSrcPath
	var newList []string
	if err := filepath.WalkDir(stageAppDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == stageAppDir {
			return nil
		}
		rel, err := filepath.Rel(stageAppDir, p)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if isExcludedFromManagedPackage(relSlash) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		newFiles[relSlash] = p
		newList = append(newList, relSlash)
		return nil
	}); err != nil {
		logStep("scan staged app failed: %v", err)
		return res, err
	}
	sort.Strings(newList)
	newExeSrc, ok := newFiles["agent_deck.exe"]
	if !ok {
		return res, errors.New("staged update directory missing agent_deck.exe")
	}
	if toNorm != "" {
		if verr := VerifyExtractedBinaryVersion(newExeSrc, toNorm); verr != nil {
			logStep("reject staged binary version mismatch: %v", verr)
			return res, verr
		}
	}

	// 2. Phase 0（只读比对 + 同物理卷预暂存，原目录零改动）
	var (
		plannedReplace []string
		plannedAdd     []string
		plannedRemove  []string
	)
	for _, rel := range newList {
		src := newFiles[rel]
		dst := filepath.Join(targetAppDir, filepath.FromSlash(rel))
		if _, statErr := os.Stat(dst); statErr == nil {
			same, serr := filesHaveSameSHA256(src, dst)
			if serr == nil && same {
				res.SkippedUnchanged++
				continue
			}
			plannedReplace = append(plannedReplace, rel)
		} else {
			plannedAdd = append(plannedAdd, rel)
		}
	}
	// 将主程序 agent_deck.exe 固定排到 plannedReplace 最后一位，最大限度压缩主 EXE 切换暴露窗口
	sort.SliceStable(plannedReplace, func(i, j int) bool {
		iExe := strings.EqualFold(plannedReplace[i], "agent_deck.exe")
		jExe := strings.EqualFold(plannedReplace[j], "agent_deck.exe")
		if iExe != jExe {
			return !iExe
		}
		return plannedReplace[i] < plannedReplace[j]
	})

	oldManaged := readManagedFilesManifest(targetAppDir)
	for _, rel := range oldManaged {
		relSlash := filepath.ToSlash(strings.TrimSpace(rel))
		if relSlash == "" || isExcludedFromManagedPackage(relSlash) {
			continue
		}
		if _, stillExists := newFiles[relSlash]; stillExists {
			continue
		}
		dst := filepath.Join(targetAppDir, filepath.FromSlash(relSlash))
		if _, err := os.Stat(dst); err == nil {
			plannedRemove = append(plannedRemove, relSlash)
		}
	}

	sameVolStage := filepath.Join(targetAppDir, fmt.Sprintf(".update_staging_%d_%d", os.Getpid(), time.Now().UnixNano()))
	if err := os.MkdirAll(sameVolStage, 0o755); err != nil {
		return res, fmt.Errorf("create same-volume stage dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(sameVolStage) }()

	sameVolFiles := make(map[string]string, len(plannedReplace)+len(plannedAdd))
	stageToSameVol := func(rel string) error {
		src := newFiles[rel]
		dstSame := filepath.Join(sameVolStage, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dstSame), 0o755); err != nil {
			return err
		}
		var err error
		if opts.ForceCopyStage {
			// 提权模式强制流式复制，严禁同卷直接 Move 把普通用户 ACL 带入受保护目录
			err = copyFileSynced(src, dstSame)
		} else {
			err = copyOrMoveToSameVolume(src, dstSame)
		}
		if err != nil {
			return fmt.Errorf("stage %s to target volume: %w", rel, err)
		}
		sameVolFiles[rel] = dstSame
		return nil
	}
	for _, rel := range plannedReplace {
		if err := stageToSameVol(rel); err != nil {
			logStep("same-volume pre-stage replace failed: %v", err)
			return res, err
		}
	}
	for _, rel := range plannedAdd {
		if err := stageToSameVol(rel); err != nil {
			logStep("same-volume pre-stage add failed: %v", err)
			return res, err
		}
	}

	// 3. Phase 1：清理已健康确认的旧 .update_previous，并预写 WAL state.json (phase="applying")
	if _, err := os.Stat(prevDir); err == nil {
		aside := prevDir + ".removing-" + strconv.Itoa(os.Getpid()) + "-" + strconv.FormatInt(time.Now().UnixNano(), 10)
		if rerr := renameWithRetry(prevDir, aside); rerr != nil {
			if rerr2 := os.RemoveAll(prevDir); rerr2 != nil {
				return res, fmt.Errorf("clear stale previous directory: %w", rerr)
			}
		} else {
			go func(p string) { _ = os.RemoveAll(p) }(aside)
		}
	}
	if err := os.MkdirAll(prevDir, 0o755); err != nil {
		return res, fmt.Errorf("create rollback dir: %w", err)
	}

	txID := newUpdateTxID()
	receiptPath := strings.TrimSpace(opts.HealthReceiptPath)
	if strings.TrimSpace(opts.DataDir) != "" && toNorm != "" {
		cleanupOldVersionReceipts(opts.DataDir, toNorm)
		if receiptPath == "" {
			receiptPath = txHealthReceiptPath(opts.DataDir, toNorm, txID)
		}
	}
	if receiptPath != "" {
		_ = os.Remove(receiptPath)
	}

	wal := updateRollbackState{
		TxID:              txID,
		AppDir:            targetAppDir,
		Phase:             updatePhaseApplying,
		FromVersion:       fromNorm,
		ToVersion:         toNorm,
		Started:           false,
		HealthReceiptPath: receiptPath,
		PlannedReplace:    plannedReplace,
		PlannedAdd:        plannedAdd,
		PlannedRemove:     plannedRemove,
		BackupDigests:     map[string]string{},
		UpdatedAt:         time.Now().UTC().Format(time.RFC3339),
	}
	if err := writeRollbackState(prevDir, wal); err != nil {
		_ = os.RemoveAll(prevDir)
		return res, fmt.Errorf("write initial WAL state: %w", err)
	}

	var (
		replaced []string
		added    []string
		removed  []string
	)
	persistWAL := func(phase string) error {
		wal.Phase = phase
		wal.Replaced = append([]string(nil), replaced...)
		wal.Added = append([]string(nil), added...)
		wal.Removed = append([]string(nil), removed...)
		wal.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		return writeRollbackState(prevDir, wal)
	}

	rollback := func(cause error) error {
		logStep("rollback triggered due to error: %v", cause)
		wal.Replaced = append([]string(nil), replaced...)
		wal.Added = append([]string(nil), added...)
		wal.Removed = append([]string(nil), removed...)
		if err := restoreFromPreviousLocked(targetAppDir, prevDir, wal); err != nil {
			return errors.Join(cause, err)
		}
		return cause
	}

	// 4. Phase 2：先 fsync 拷贝旧文件到 .update_previous 并持久化 WAL，再执行单步原子 MoveFileExW(MOVEFILE_REPLACE_EXISTING)：
	//    - 对所有非运行文件（含独立助手/提权助手模式下的 agent_deck.exe）：全程单步 NTFS 原子覆盖，零缺位空窗、无 ReplaceFileW 半移态问题；
	//    - 仅当直接同进程调用且目标正被当前进程映像锁定时：先预布独立旧版恢复看门狗 (--updater-apply-guard)，再将运行中旧文件移至同卷暂存并极速落位。
	for idx, rel := range plannedReplace {
		dst := filepath.Join(targetAppDir, filepath.FromSlash(rel))
		bak := filepath.Join(prevDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(bak), 0o755); err != nil {
			return res, rollback(err)
		}
		// 严格先写 *.bak.tmp + fsync 再原子改名落位到 bak（杜绝复制中途崩溃留下半文件），并记录备份 SHA256 摘要
		bakSHA, err := copyFileAtomicWithSHA256(dst, bak)
		if err != nil {
			return res, rollback(fmt.Errorf("backup copy %s: %w", rel, err))
		}
		wal.BackupDigests[rel] = bakSHA
		// 完整备份已原子落盘：立刻登记 replaced 并刷新 WAL，保证后续任何异常或断电都有完整可验证的恢复记录
		replaced = append(replaced, rel)
		if err := persistWAL(updatePhaseApplying); err != nil {
			return res, rollback(fmt.Errorf("persist WAL before replacing %s: %w", rel, err))
		}

		isMainExe := strings.EqualFold(rel, "agent_deck.exe")
		replaceErr := atomicMoveReplaceFn(sameVolFiles[rel], dst)
		if replaceErr != nil {
			if !isFileInUseErr(replaceErr) {
				return res, rollback(fmt.Errorf("atomic replace %s: %w", rel, replaceErr))
			}
			// 仅限同进程运行中映像占锁回退：在移走主 EXE 之前先启动独立旧版恢复守卫，确保即便中途进程被杀也能自动还原主 EXE！
			if isMainExe && !opts.DisableApplyGuard {
				_ = spawnApplyRecoveryGuard(targetAppDir, txID, os.Getpid())
			}
			displaced := filepath.Join(sameVolStage, fmt.Sprintf(".displaced_%d_%s", idx, filepath.Base(dst)))
			if merr := renameWithRetry(dst, displaced); merr != nil {
				return res, rollback(fmt.Errorf("displace in-use %s: %w", rel, merr))
			}
			var installErr error
			if isMainExe {
				installErr = renameFastRetry(sameVolFiles[rel], dst)
			} else {
				installErr = renameWithRetry(sameVolFiles[rel], dst)
			}
			if installErr != nil {
				// 尽力把被移开的正在运行旧文件立刻放回原位，随后交由 rollback 完整收口
				_ = renameWithRetry(displaced, dst)
				return res, rollback(fmt.Errorf("install replacement %s: %w", rel, installErr))
			}
		}
		if opts.ResetInheritedACL {
			if aclErr := resetFileACLToInheritParent(dst); aclErr != nil {
				return res, rollback(fmt.Errorf("reset inherited ACL on %s: %w", rel, aclErr))
			}
		}
		res.ReplacedFiles++
	}

	for _, rel := range plannedAdd {
		dst := filepath.Join(targetAppDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return res, rollback(err)
		}
		if err := renameWithRetry(sameVolFiles[rel], dst); err != nil {
			return res, rollback(fmt.Errorf("install new %s: %w", rel, err))
		}
		added = append(added, rel)
		if opts.ResetInheritedACL {
			if aclErr := resetFileACLToInheritParent(dst); aclErr != nil {
				return res, rollback(fmt.Errorf("reset inherited ACL on %s: %w", rel, aclErr))
			}
		}
		res.AddedFiles++
		if err := persistWAL(updatePhaseApplying); err != nil {
			return res, rollback(fmt.Errorf("persist WAL after add %s: %w", rel, err))
		}
	}

	for _, rel := range plannedRemove {
		dst := filepath.Join(targetAppDir, filepath.FromSlash(rel))
		bak := filepath.Join(prevDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(bak), 0o755); err != nil {
			return res, rollback(err)
		}
		if err := renameWithRetry(dst, bak); err != nil {
			return res, rollback(fmt.Errorf("remove obsolete %s: %w", rel, err))
		}
		removed = append(removed, rel)
		res.RemovedFiles++
		if err := persistWAL(updatePhaseApplying); err != nil {
			return res, rollback(fmt.Errorf("persist WAL after remove %s: %w", rel, err))
		}
	}

	// 5. Phase 3：提交受管清单与最终 pending_start 状态（失败必须回滚，绝不静默返回成功）
	if err := writeManagedFilesManifest(targetAppDir, toNorm, newList); err != nil {
		return res, rollback(fmt.Errorf("write managed files manifest: %w", err))
	}
	if opts.ResetInheritedACL {
		_ = resetFileACLToInheritParent(filepath.Join(targetAppDir, managedFilesManifestName))
	}
	if err := persistWAL(updatePhasePendingStart); err != nil {
		return res, rollback(fmt.Errorf("commit final rollback state: %w", err))
	}

	// 6. 若当前目录为 NSIS 安装目录，同步更新 Windows 卸载注册表 DisplayVersion
	if regErr := RefreshUninstallVersion(targetAppDir, toNorm); regErr == nil {
		res.RegistryUpdated = true
	} else {
		logStep("warning: refresh uninstall registry failed: %v", regErr)
	}

	logStep("completed in-place update v%s -> v%s (replaced=%d added=%d removed=%d skipped=%d)",
		fromNorm, toNorm, res.ReplacedFiles, res.AddedFiles, res.RemovedFiles, res.SkippedUnchanged)
	return res, nil
}

func newUpdateTxID() string {
	var rnd [16]byte
	_, _ = rand.Read(rnd[:])
	return hex.EncodeToString(rnd[:])
}

func txHealthReceiptPath(dataDir, toVer, txID string) string {
	norm := strings.TrimPrefix(strings.TrimSpace(toVer), "v")
	if strings.TrimSpace(dataDir) == "" || norm == "" {
		return ""
	}
	if strings.TrimSpace(txID) != "" {
		return filepath.Join(filepath.Clean(dataDir), "state", fmt.Sprintf("update_health_v%s_%s.json", norm, strings.TrimSpace(txID)))
	}
	return filepath.Join(filepath.Clean(dataDir), "state", "update_health_v"+norm+".json")
}

func defaultHealthReceiptPath(dataDir, toVer string) string {
	return txHealthReceiptPath(dataDir, toVer, "")
}

func cleanupOldVersionReceipts(dataDir, toVer string) {
	norm := strings.TrimPrefix(strings.TrimSpace(toVer), "v")
	if strings.TrimSpace(dataDir) == "" || norm == "" {
		return
	}
	stateDir := filepath.Join(filepath.Clean(dataDir), "state")
	entries, err := os.ReadDir(stateDir)
	if err != nil {
		return
	}
	exact := "update_health_v" + norm + ".json"
	prefix := "update_health_v" + norm + "_"
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.EqualFold(name, exact) || (strings.HasPrefix(strings.ToLower(name), strings.ToLower(prefix)) && strings.HasSuffix(strings.ToLower(name), ".json")) {
			_ = os.Remove(filepath.Join(stateDir, name))
		}
	}
}

func matchHealthReceiptRecord(rec healthReceipt, appDir string, st updateRollbackState) bool {
	if !strings.EqualFold(strings.TrimSpace(rec.Status), "healthy") {
		return false
	}
	toNorm := strings.TrimPrefix(strings.TrimSpace(st.ToVersion), "v")
	if toNorm != "" && !strings.EqualFold(strings.TrimPrefix(strings.TrimSpace(rec.Version), "v"), toNorm) {
		return false
	}
	wantTx := strings.TrimSpace(st.TxID)
	if wantTx != "" {
		if !strings.EqualFold(strings.TrimSpace(rec.TxID), wantTx) {
			return false
		}
	} else if strings.TrimSpace(rec.TxID) != "" {
		// 事务未绑定 TxID 时，绝不接受带另一事务 TxID 的回执
		return false
	}
	wantDir := strings.TrimSpace(st.AppDir)
	if wantDir == "" {
		wantDir = strings.TrimSpace(appDir)
	}
	if wantDir != "" {
		if strings.TrimSpace(rec.AppDir) != "" && !sameDirectoryPath(rec.AppDir, wantDir) {
			return false
		}
		if wantTx != "" && strings.TrimSpace(rec.AppDir) == "" {
			return false
		}
	}
	return true
}

// isUpdateConfirmedHealthy 校验健康标记或健康回执是否严格匹配当前更新事务（TxID + 安装目录 + 版本）。
// 任何处于 applying（未完成替换）阶段的 WAL 事务永远返回 false，绝不允许历史回执覆盖未完成事务！
func isUpdateConfirmedHealthy(appDir, prevDir, dataDir string, st updateRollbackState) bool {
	if rollbackRecoveryPending(st) || st.Phase == updatePhaseRolledBack {
		return false
	}
	toNorm := strings.TrimPrefix(strings.TrimSpace(st.ToVersion), "v")
	if prevDir != "" {
		if raw, err := os.ReadFile(filepath.Join(prevDir, updateHealthyMarkerName)); err == nil {
			var rec healthReceipt
			if json.Unmarshal(raw, &rec) == nil && strings.TrimSpace(rec.Status) != "" {
				if matchHealthReceiptRecord(rec, appDir, st) {
					return true
				}
			} else if strings.TrimSpace(st.TxID) == "" {
				// 仅向后兼容旧版无 TxID 的纯文本 healthy.ok
				txt := strings.TrimPrefix(strings.TrimSpace(string(raw)), "v")
				if txt == "" || strings.EqualFold(txt, "ok") || (toNorm != "" && strings.EqualFold(txt, toNorm)) {
					return true
				}
			}
		}
	}
	// 仅读取当前 WAL 显式登记的事务专属回执路径，绝不盲读按版本命名的历史全局回执！
	receiptPath := strings.TrimSpace(st.HealthReceiptPath)
	if receiptPath != "" {
		if raw, err := os.ReadFile(receiptPath); err == nil {
			var rec healthReceipt
			if json.Unmarshal(raw, &rec) == nil && matchHealthReceiptRecord(rec, appDir, st) {
				return true
			}
		}
	}
	_ = dataDir
	return false
}

func writeHealthReceipt(path, version, txID, appDir string) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.Marshal(healthReceipt{
		TxID:    strings.TrimSpace(txID),
		AppDir:  filepath.Clean(strings.TrimSpace(appDir)),
		Version: strings.TrimPrefix(strings.TrimSpace(version), "v"),
		Status:  "healthy",
		At:      time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o600); err != nil {
		return err
	}
	return renameWithRetry(tmp, path)
}

// CheckUpdatedStart 在赢得主实例单实例锁之后、打开数据库之前执行启动健康看门狗检查：
//   - 若 .update_previous 中 WAL 损坏、不可读或存在未确认孤儿备份：直接返回 StartActionAbort 保留备份，绝不放行开库；
//   - 若发现 phase == "applying"（替换中途断电）：优先于任何健康回执立即原子恢复旧版，失败返回 StartActionAbort；
//   - 若发现已通过本事务（TxID + 安装目录 + 版本）确认健康：直接清理残留并继续启动，绝不误回滚；
//   - 若发现首启崩溃（Started=true 且 started.lock 无主）：自动回滚旧版并重拉，任一步失败返回 StartActionAbort。
func CheckUpdatedStart(appDir, dataDir, currentVersion string, beforeRelaunch ...func()) StartCheckResult {
	appDir = filepath.Clean(strings.TrimSpace(appDir))
	if appDir == "" {
		return StartCheckResult{Action: StartActionContinue}
	}
	curNorm := strings.TrimPrefix(strings.TrimSpace(currentVersion), "v")
	prevDir := filepath.Join(appDir, updatePreviousDirName)

	st, exists, err := inspectRollbackDir(prevDir)
	if err != nil {
		return StartCheckResult{
			Action: StartActionAbort,
			Err:    fmt.Errorf("unreadable or corrupted update transaction in .update_previous (backup preserved): %w", err),
		}
	}
	if !exists {
		if _, serr := os.Stat(prevDir); serr == nil && CanWriteAppDir(appDir) {
			aside := prevDir + ".removing-" + strconv.Itoa(os.Getpid()) + "-" + strconv.FormatInt(time.Now().UnixNano(), 10)
			if rerr := renameWithRetry(prevDir, aside); rerr == nil {
				go func(p string) { _ = os.RemoveAll(p) }(aside)
			} else {
				go func(p string) { _ = os.RemoveAll(p) }(prevDir)
			}
		}
		go cleanupResidualUpdateDirs(appDir)
		return StartCheckResult{Action: StartActionContinue}
	}

	// 未完成回滚必须先于版本判断处理，包括主 EXE 已恢复为旧版的情形。
	if rollbackRecoveryPending(st) || st.Phase == updatePhaseRolledBack {
		if !(st.Phase == updatePhaseRolledBack && curNorm == strings.TrimPrefix(strings.TrimSpace(st.FromVersion), "v")) && rollbackNeedsExit(appDir) {
			return startRollbackAfterExit(appDir, dataDir, st, beforeRelaunch)
		}
		if rerr := restoreFromPrevious(appDir, prevDir, st); rerr != nil {
			return StartCheckResult{
				Action: StartActionAbort,
				Err:    fmt.Errorf("interrupted update recovery failed (backup preserved in .update_previous): %w", rerr),
			}
		}
		_ = RefreshUninstallVersion(appDir, st.FromVersion)
		if st.Phase == updatePhaseRolledBack && curNorm == strings.TrimPrefix(strings.TrimSpace(st.FromVersion), "v") {
			return StartCheckResult{Action: StartActionContinue}
		}
		for _, fn := range beforeRelaunch {
			if fn != nil {
				fn()
			}
		}
		targetExe := filepath.Join(appDir, "agent_deck.exe")
		if lerr := RelaunchSelf(targetExe, appDir, FilterRestartArgs(os.Args[1:])); lerr != nil {
			return StartCheckResult{
				Action:          StartActionAbort,
				RestoredVersion: st.FromVersion,
				Err:             fmt.Errorf("restored v%s after interrupted update, but automatic relaunch failed: %w", st.FromVersion, lerr),
			}
		}
		return StartCheckResult{Action: StartActionRelaunched, RestoredVersion: st.FromVersion}
	}

	// 2. 若本次更新事务已写入匹配的 healthy.ok 或事务专属健康回执，绝不误判为崩溃回滚！
	if isUpdateConfirmedHealthy(appDir, prevDir, dataDir, st) {
		if CanWriteAppDir(appDir) {
			aside := prevDir + ".removing-" + strconv.Itoa(os.Getpid()) + "-" + strconv.FormatInt(time.Now().UnixNano(), 10)
			if rerr := renameWithRetry(prevDir, aside); rerr == nil {
				go func(p string) { _ = os.RemoveAll(p) }(aside)
			} else {
				go func(p string) { _ = os.RemoveAll(p) }(prevDir)
			}
			if rp := strings.TrimSpace(st.HealthReceiptPath); rp != "" {
				_ = os.Remove(rp)
			}
			go cleanupResidualUpdateDirs(appDir)
		}
		return StartCheckResult{Action: StartActionContinue}
	}

	if strings.TrimPrefix(strings.TrimSpace(st.ToVersion), "v") != curNorm {
		go cleanupResidualUpdateDirs(appDir)
		return StartCheckResult{Action: StartActionContinue}
	}

	// 3. 只读受保护目录（如 Program Files）：普通用户无法写 .update_previous，登记事务专属用户可写健康回执路径
	receiptPath := strings.TrimSpace(st.HealthReceiptPath)
	if receiptPath == "" && strings.TrimSpace(dataDir) != "" {
		receiptPath = txHealthReceiptPath(dataDir, curNorm, st.TxID)
	}
	if !CanWriteAppDir(appDir) {
		healthyWatchdog.mu.Lock()
		healthyWatchdog.appDir = appDir
		healthyWatchdog.version = curNorm
		healthyWatchdog.txID = st.TxID
		healthyWatchdog.receiptPath = receiptPath
		healthyWatchdog.mu.Unlock()
		return StartCheckResult{Action: StartActionContinue}
	}

	lockFile, err := tryAcquireExclusiveFileLock(filepath.Join(prevDir, updateStartedLockName))
	if err != nil || lockFile == nil {
		// 另一份首启实例仍在运行，绝不误判为崩溃回滚
		return StartCheckResult{Action: StartActionContinue}
	}

	if !st.Started {
		st.Started = true
		if werr := writeRollbackState(prevDir, st); werr != nil {
			_ = lockFile.Close()
			return StartCheckResult{Action: StartActionContinue}
		}
		healthyWatchdog.mu.Lock()
		healthyWatchdog.lock = lockFile
		healthyWatchdog.appDir = appDir
		healthyWatchdog.version = curNorm
		healthyWatchdog.txID = st.TxID
		healthyWatchdog.receiptPath = receiptPath
		healthyWatchdog.mu.Unlock()
		go cleanupResidualUpdateDirs(appDir)
		return StartCheckResult{Action: StartActionContinue}
	}

	// 4. 上一次首次启动未通过健康确认即异常退出 -> 执行全自动防砖回滚
	_ = lockFile.Close()
	if rollbackNeedsExit(appDir) {
		return startRollbackAfterExit(appDir, dataDir, st, beforeRelaunch)
	}
	if rerr := restoreFromPrevious(appDir, prevDir, st); rerr != nil {
		// 严禁在回滚失败时删除 prevDir，同时返回 StartActionAbort 绝不继续开库！
		return StartCheckResult{
			Action: StartActionAbort,
			Err:    fmt.Errorf("automatic rollback to v%s failed (backup preserved in .update_previous): %w", st.FromVersion, rerr),
		}
	}
	_ = RefreshUninstallVersion(appDir, st.FromVersion)
	if strings.TrimSpace(dataDir) != "" {
		_ = writeRolledBackNotice(dataDir, RolledBackNotice{
			RolledBackVersion: st.ToVersion,
			RestoredVersion:   st.FromVersion,
			At:                time.Now().UTC().Format(time.RFC3339),
			Notified:          false,
		})
	}
	for _, fn := range beforeRelaunch {
		if fn != nil {
			fn()
		}
	}
	targetExe := filepath.Join(appDir, "agent_deck.exe")
	if lerr := RelaunchSelf(targetExe, appDir, FilterRestartArgs(os.Args[1:])); lerr != nil {
		// 此时单实例锁已释放，绝不可返回 Continue 继续运行！
		return StartCheckResult{
			Action:          StartActionAbort,
			RestoredVersion: st.FromVersion,
			Err:             fmt.Errorf("rolled back to v%s, but failed to relaunch automatically: %w", st.FromVersion, lerr),
		}
	}
	return StartCheckResult{Action: StartActionRelaunched, RestoredVersion: st.FromVersion}
}

// ConfirmHealthyStart 在主窗口首次显示或应用优雅退出时确认新版启动健康：
//   - 写入用户可写健康回执（覆盖只读 Program Files 场景，通知提权看门狗收尾）；
//   - 写入带版本号的 prevDir/healthy.ok（即使 prevDir 短暂占锁无法改名，下次启动也识别为已健康绝不误回滚）；
//   - 异步安全清理可写的旧版备份目录。
func ConfirmHealthyStart() {
	healthyWatchdog.mu.Lock()
	lock := healthyWatchdog.lock
	appDir := healthyWatchdog.appDir
	version := healthyWatchdog.version
	txID := healthyWatchdog.txID
	receiptPath := healthyWatchdog.receiptPath
	healthyWatchdog.lock = nil
	healthyWatchdog.appDir = ""
	healthyWatchdog.version = ""
	healthyWatchdog.txID = ""
	healthyWatchdog.receiptPath = ""
	healthyWatchdog.mu.Unlock()

	if lock != nil {
		_ = lock.Close()
	}
	if receiptPath != "" {
		_ = writeHealthReceipt(receiptPath, version, txID, appDir)
	}
	if appDir == "" || !CanWriteAppDir(appDir) {
		return
	}
	prevDir := filepath.Join(appDir, updatePreviousDirName)
	if _, err := os.Stat(prevDir); err == nil {
		_ = writeHealthReceipt(filepath.Join(prevDir, updateHealthyMarkerName), version, txID, appDir)
		aside := prevDir + ".removing-" + strconv.Itoa(os.Getpid()) + "-" + strconv.FormatInt(time.Now().UnixNano(), 10)
		if err := renameWithRetry(prevDir, aside); err == nil {
			if receiptPath != "" {
				_ = os.Remove(receiptPath)
			}
			go func(p string) {
				time.Sleep(400 * time.Millisecond)
				_ = os.RemoveAll(p)
			}(aside)
		}
	}
	go cleanupResidualUpdateDirs(appDir)
}

func isRollbackMetaFile(relSlash string) bool {
	base := strings.ToLower(relSlash)
	return base == updateStateFileName ||
		base == updateStartedLockName ||
		base == updateHealthyMarkerName ||
		strings.HasSuffix(base, ".tmp")
}

// restoreFromPrevious 获取目录更新锁后将 .update_previous 中的旧文件完整还原回 appDir。
func restoreFromPrevious(appDir, prevDir string, st updateRollbackState) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	lock, err := AcquireUpdateLock(ctx, appDir)
	if err != nil {
		return err
	}
	defer lock.Release()
	return restoreFromPreviousLocked(appDir, prevDir, st)
}

// restoreFromPreviousLocked 在调用方已持有目录更新锁的情况下还原旧文件。
// 任何文件（Added/Replaced/Removed 或兜底备份文件）恢复失败都会记录错误并完整保留 prevDir，绝不误删备份！
func rollbackRecoveryPending(st updateRollbackState) bool {
	return st.Phase == updatePhaseApplying || st.Phase == updatePhaseRollingBack ||
		(st.Phase != updatePhaseRolledBack && len(st.Restored) > 0)
}

func cleanupCompletedRollback(appDir, prevDir string) {
	// 先原子移走整笔已完成事务，再尽力清理；目录被运行中的助手占用时保留完成 WAL。
	aside := prevDir + ".removing-" + strconv.Itoa(os.Getpid()) + "-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	if err := os.Rename(prevDir, aside); err == nil {
		_ = os.RemoveAll(aside)
	}
}

func restoreFromPreviousLocked(appDir, prevDir string, st updateRollbackState) error {
	if st.Phase == updatePhaseRolledBack {
		cleanupCompletedRollback(appDir, prevDir)
		return nil
	}
	st.Phase = updatePhaseRollingBack
	st.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := writeRollbackState(prevDir, st); err != nil {
		return fmt.Errorf("persist rollback intent: %w", err)
	}

	var rbErrs []error
	handled := map[string]bool{}
	alreadyRestored := map[string]bool{}
	for _, rel := range st.Restored {
		alreadyRestored[filepath.ToSlash(rel)] = true
	}

	seenAdd := map[string]bool{}
	for _, rel := range append(append([]string(nil), st.Added...), st.PlannedAdd...) {
		if seenAdd[rel] {
			continue
		}
		seenAdd[rel] = true
		dst := filepath.Join(appDir, filepath.FromSlash(rel))
		if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
			rbErrs = append(rbErrs, fmt.Errorf("remove added %s: %w", rel, err))
		}
	}

	var progressErr error
	restoreOne := func(rel string, required, onlyIfDstMissing bool) {
		relSlash := filepath.ToSlash(rel)
		if handled[relSlash] || progressErr != nil {
			return
		}
		handled[relSlash] = true
		if alreadyRestored[relSlash] {
			return
		}
		dst := filepath.Join(appDir, filepath.FromSlash(relSlash))
		bak := filepath.Join(prevDir, filepath.FromSlash(relSlash))
		if onlyIfDstMissing {
			if _, err := os.Stat(dst); err == nil {
				return
			} else if !errors.Is(err, os.ErrNotExist) {
				rbErrs = append(rbErrs, fmt.Errorf("inspect original %s: %w", relSlash, err))
				return
			}
		}
		if _, err := os.Stat(bak); err != nil {
			if required {
				rbErrs = append(rbErrs, fmt.Errorf("missing or unreadable backup file %s: %w", relSlash, err))
			}
			return
		}
		if expectedSHA := strings.TrimSpace(st.BackupDigests[relSlash]); expectedSHA != "" {
			gotSHA, _, err := fileSHA256AndSize(bak)
			if err != nil || !strings.EqualFold(gotSHA, expectedSHA) {
				rbErrs = append(rbErrs, fmt.Errorf("corrupted backup digest for %s (want=%s got=%s err=%v)", relSlash, expectedSHA, gotSHA, err))
				return
			}
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			rbErrs = append(rbErrs, fmt.Errorf("mkdir for %s: %w", relSlash, err))
			return
		}
		if err := restoreFileKeepingBackup(bak, dst); err != nil {
			rbErrs = append(rbErrs, fmt.Errorf("restore previous %s: %w", relSlash, err))
			return
		}
		st.Restored = append(st.Restored, relSlash)
		st.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		if err := writeRollbackState(prevDir, st); err != nil {
			progressErr = fmt.Errorf("persist restored file %s: %w", relSlash, err)
			rbErrs = append(rbErrs, progressErr)
			return
		}
		alreadyRestored[relSlash] = true
		// 备份保留到整笔回滚完成，避免后续写盘故障消耗最后一个恢复来源。
	}

	for _, rel := range st.Replaced {
		restoreOne(rel, true, false)
	}
	for _, rel := range st.Removed {
		restoreOne(rel, true, false)
	}
	if err := filepath.WalkDir(prevDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(prevDir, p)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if !isRollbackMetaFile(relSlash) {
			restoreOne(relSlash, false, true)
		}
		return nil
	}); err != nil {
		rbErrs = append(rbErrs, fmt.Errorf("scan rollback backups: %w", err))
	}
	if len(rbErrs) > 0 {
		return errors.Join(rbErrs...)
	}
	st.Phase = updatePhaseRolledBack
	st.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := writeRollbackState(prevDir, st); err != nil {
		return fmt.Errorf("commit completed rollback: %w", err)
	}
	cleanupCompletedRollback(appDir, prevDir)
	return nil
}

// restoreFileKeepingBackup 先完整复制并同步临时文件，再原子覆盖；任何失败都保留原文件和备份。
func restoreFileKeepingBackup(bak, dst string) error {
	if info, err := os.Stat(dst); err == nil && info.Mode().IsRegular() {
		if same, err := filesHaveSameSHA256(bak, dst); err != nil {
			return err
		} else if same {
			return nil
		}
	}
	tmp := fmt.Sprintf("%s.restore-%d-%d", dst, os.Getpid(), time.Now().UnixNano())
	defer os.Remove(tmp)
	if err := copyFileSynced(bak, tmp); err != nil {
		return err
	}
	return atomicMoveReplaceFn(tmp, dst)
}

// restoreFileFromBackup 将单个备份文件还原到 dst：优先同盘原子改名；
// 若备份文件恰好是当前看门狗自身或受占无法移动，则回退流式复制+同盘原子改名，确保恢复成功。
func restoreFileFromBackup(bak, dst string) error {
	if err := renameWithRetry(bak, dst); err == nil {
		return nil
	}
	tmp := fmt.Sprintf("%s.restore-%d-%d", dst, os.Getpid(), time.Now().UnixNano())
	if err := copyFileSynced(bak, tmp); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := renameWithRetry(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	_ = os.Remove(bak)
	return nil
}

var scheduledRelaunch struct {
	mu      sync.Mutex
	pending bool
	exePath string
	workDir string
	dataDir string
	fromVer string
	toVer   string
	args    []string
}

// ScheduleRelaunchOnExit 登记一次在主进程全部数据库与单实例锁释放完成后执行的自重启任务。
func ScheduleRelaunchOnExit(exePath, workDir string, launchArgs []string) {
	ScheduleRelaunchWithWatchdog(exePath, workDir, "", "", "", launchArgs)
}

// ScheduleRelaunchWithWatchdog 登记退出后拉起新版并附带独立健康旧版看门狗守卫的任务。
func ScheduleRelaunchWithWatchdog(exePath, workDir, dataDir, fromVer, toVer string, launchArgs []string) {
	scheduledRelaunch.mu.Lock()
	scheduledRelaunch.pending = true
	scheduledRelaunch.exePath = exePath
	scheduledRelaunch.workDir = workDir
	scheduledRelaunch.dataDir = dataDir
	scheduledRelaunch.fromVer = strings.TrimPrefix(strings.TrimSpace(fromVer), "v")
	scheduledRelaunch.toVer = strings.TrimPrefix(strings.TrimSpace(toVer), "v")
	scheduledRelaunch.args = append([]string(nil), launchArgs...)
	scheduledRelaunch.mu.Unlock()
}

// HasScheduledRelaunch 返回当前是否仍有待执行的退出后自重启任务。
func HasScheduledRelaunch() bool {
	scheduledRelaunch.mu.Lock()
	defer scheduledRelaunch.mu.Unlock()
	return scheduledRelaunch.pending && strings.TrimSpace(scheduledRelaunch.exePath) != ""
}

// ClearScheduledRelaunch 取消已登记的退出后自重启任务（仅在用户真正放弃退出时调用）。
func ClearScheduledRelaunch() {
	scheduledRelaunch.mu.Lock()
	scheduledRelaunch.pending = false
	scheduledRelaunch.exePath = ""
	scheduledRelaunch.workDir = ""
	scheduledRelaunch.dataDir = ""
	scheduledRelaunch.fromVer = ""
	scheduledRelaunch.toVer = ""
	scheduledRelaunch.args = nil
	scheduledRelaunch.mu.Unlock()
}

// ExecuteScheduledRelaunch 在 main() 关停全部数据库并释放单实例锁之后调用，启动热替换就位的新版进程。
func ExecuteScheduledRelaunch() error {
	scheduledRelaunch.mu.Lock()
	pending := scheduledRelaunch.pending
	exePath := scheduledRelaunch.exePath
	workDir := scheduledRelaunch.workDir
	dataDir := scheduledRelaunch.dataDir
	fromVer := scheduledRelaunch.fromVer
	toVer := scheduledRelaunch.toVer
	args := scheduledRelaunch.args
	scheduledRelaunch.pending = false
	scheduledRelaunch.mu.Unlock()
	if !pending || strings.TrimSpace(exePath) == "" {
		return nil
	}

	filteredArgs := FilterRestartArgs(args)
	appDir := filepath.Dir(exePath)
	pid, err := relaunchGUIPID(exePath, workDir, filteredArgs, false)
	if err != nil {
		// 新版二进制严重损坏连启动都失败：当前健康旧版进程仍在内存里，立刻现场原子回滚并重启旧版！
		if fromVer != "" && toVer != "" {
			if rbErr := rollbackFromActiveOldProcess(appDir, dataDir, fromVer, toVer, filteredArgs, false); rbErr == nil {
				return nil
			}
		}
		return err
	}

	if fromVer != "" && toVer != "" && pid > 0 {
		txID := ""
		if st, serr := readRollbackState(filepath.Join(appDir, updatePreviousDirName)); serr == nil {
			txID = strings.TrimSpace(st.TxID)
		}
		_ = spawnIndependentWatchdog(appDir, dataDir, fromVer, toVer, txID, "", pid, filteredArgs, false)
	}
	return nil
}

func buildWatchdogArgs(appDir, dataDir, fromVer, toVer, txID, receiptPath string, childPID int, launchArgs []string, mustDeElevate bool) []string {
	rawArgs, _ := json.Marshal(launchArgs)
	argsB64 := base64.RawURLEncoding.EncodeToString(rawArgs)
	args := []string{
		"--updater-watchdog",
		"--app-dir", appDir,
		"--data-dir", dataDir,
		"--from", fromVer,
		"--to", toVer,
		"--tx-id", txID,
		"--receipt", receiptPath,
		"--pid", strconv.Itoa(childPID),
		"--args-b64", argsB64,
	}
	if mustDeElevate {
		args = append(args, "--must-deelevate")
	}
	return args
}

func spawnIndependentWatchdog(appDir, dataDir, fromVer, toVer, txID, receiptPath string, childPID int, launchArgs []string, mustDeElevate bool) error {
	oldExe := filepath.Join(appDir, updatePreviousDirName, "agent_deck.exe")
	if _, err := os.Stat(oldExe); err != nil {
		return err
	}
	cmd := exec.Command(oldExe, buildWatchdogArgs(appDir, dataDir, fromVer, toVer, txID, receiptPath, childPID, launchArgs, mustDeElevate)...)
	cmd.Dir = appDir
	configureHiddenHelperProcess(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}

func rollbackFromActiveOldProcess(appDir, dataDir, fromVer, toVer string, launchArgs []string, mustDeElevate bool) error {
	prevDir := filepath.Join(appDir, updatePreviousDirName)
	st, err := readRollbackState(prevDir)
	if err != nil {
		return err
	}
	if err := restoreFromPrevious(appDir, prevDir, st); err != nil {
		return err
	}
	_ = RefreshUninstallVersion(appDir, fromVer)
	if strings.TrimSpace(dataDir) != "" {
		_ = writeRolledBackNotice(dataDir, RolledBackNotice{
			RolledBackVersion: toVer,
			RestoredVersion:   fromVer,
			At:                time.Now().UTC().Format(time.RFC3339),
			Notified:          false,
		})
	}
	targetExe := filepath.Join(appDir, "agent_deck.exe")
	// 若由提权更新派生（mustDeElevate=true），必须走严格降权拉起，降权失败拒绝启动管理员 GUI！
	_, err = relaunchGUIPID(targetExe, appDir, FilterRestartArgs(launchArgs), mustDeElevate)
	return err
}

func spawnApplyRecoveryGuard(appDir, txID string, parentPID int) error {
	oldExe := filepath.Join(appDir, updatePreviousDirName, "agent_deck.exe")
	if _, err := os.Stat(oldExe); err != nil {
		return err
	}
	if err := validateWindowsPEHeader(oldExe); err != nil {
		return err
	}
	cmd := exec.Command(oldExe,
		"--updater-apply-guard",
		"--app-dir", appDir,
		"--tx-id", txID,
		"--parent-pid", strconv.Itoa(parentPID),
	)
	cmd.Dir = appDir
	configureHiddenHelperProcess(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}

// LaunchLocalInPlaceApply 在可写目录中把健康旧版 EXE 拷贝到暂存辅助路径并拉起非提权后台助手：
// 父进程提交并退出后，appDir/agent_deck.exe 彻底卸载，助手即可执行单步零空窗 MoveFileExW 原子覆盖并无缝转入看门狗守卫。
func LaunchLocalInPlaceApply(currentExe, tempDir string, opts LocalApplyOptions) error {
	helperDir := filepath.Join(filepath.Clean(strings.TrimSpace(tempDir)), fmt.Sprintf("update_helper_%d_%d", os.Getpid(), time.Now().UnixNano()))
	if err := EnsureOwnedStageDir(helperDir, opts.ToVersion); err != nil {
		return err
	}
	helperExe := filepath.Join(helperDir, "agent_deck_apply_helper.exe")
	if err := copyOwnedHelper(currentExe, helperExe); err != nil {
		_ = os.RemoveAll(helperDir)
		return err
	}
	rawArgs, _ := json.Marshal(updateRestartArgs(opts.LaunchArgs, opts.DataDir))
	argsB64 := base64.RawURLEncoding.EncodeToString(rawArgs)
	cmd := exec.Command(helperExe,
		"--updater-apply",
		"--stage", filepath.Clean(opts.StagedAppDir),
		"--target", filepath.Clean(opts.TargetAppDir),
		"--from", strings.TrimPrefix(strings.TrimSpace(opts.FromVersion), "v"),
		"--to", strings.TrimPrefix(strings.TrimSpace(opts.ToVersion), "v"),
		"--data-dir", filepath.Clean(opts.DataDir),
		"--log", strings.TrimSpace(opts.LogPath),
		"--relaunch-exe", filepath.Clean(opts.RelaunchExe),
		"--relaunch-workdir", filepath.Clean(opts.RelaunchWorkDir),
		"--parent-pid", strconv.Itoa(opts.ParentPID),
		"--handoff-file", filepath.Clean(opts.HandoffFile),
		"--args-b64", argsB64,
	)
	cmd.Dir = helperDir
	configureHiddenHelperProcess(cmd)
	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(helperDir)
		return err
	}
	_ = cmd.Process.Release()
	return nil
}

// HandleInternalUpdateArgs 在 main() 最顶部处理无需 GPU/DB 的轻量更新内部命令：
//   - --updater-watchdog：由健康旧版运行的独立短命看门狗，守卫新版首启（含事务健康回执清理与严格降权回滚）；
//   - --updater-apply-guard：同进程热替换前预布的独立恢复守卫，若父进程在替换窗口中被强杀/崩溃立即恢复主 EXE；
//   - --updater-apply：可写目录父进程退出后单步零空窗原位替换 + 内联看门狗；
//   - --updater-elevated-apply：只读目录提权原地热替换（先拿更新锁再放父退出 -> 管理员私有目录拷贝重验签 -> 继承 ACL 单步原子替换 -> 严格降权重启/失败立即回滚）；
//   - --updater-elevated-installer：只读目录仅安装包兜底（先拿更新锁再放父退出 -> 管理员私有目录拷贝重验签 -> /S /D=<origDir> -> 严格降权重启）。
func HandleInternalUpdateArgs(args []string) (handled bool, exitCode int) {
	if len(args) == 0 {
		return false, 0
	}
	switch strings.TrimSpace(args[0]) {
	case "--updater-rollback":
		return true, runRollbackHelper(args[1:])
	case "--updater-watchdog":
		return true, runUpdaterWatchdog(args[1:])
	case "--updater-apply-guard":
		return true, runApplyRecoveryGuard(args[1:])
	case "--updater-apply":
		return true, runLocalInPlaceApply(args[1:])
	case "--updater-elevated-apply":
		return true, runElevatedInPlaceApply(args[1:])
	case "--updater-elevated-installer":
		return true, runElevatedInstallerHelper(args[1:])
	default:
		return false, 0
	}
}

func runApplyRecoveryGuard(args []string) int {
	fs := flag.NewFlagSet("updater-apply-guard", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	appDir := fs.String("app-dir", "", "")
	txID := fs.String("tx-id", "", "")
	parentPID := fs.Int("parent-pid", 0, "")
	if err := fs.Parse(args); err != nil || *parentPID <= 0 || strings.TrimSpace(*appDir) == "" {
		return 0
	}
	cleanAppDir := filepath.Clean(*appDir)
	prevDir := filepath.Join(cleanAppDir, updatePreviousDirName)
	wantTx := strings.TrimSpace(*txID)

	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		st, err := readRollbackState(prevDir)
		if err != nil {
			// WAL 已被正常删除或回滚完成，守卫退出
			if errors.Is(err, os.ErrNotExist) {
				return 0
			}
		} else {
			if wantTx != "" && st.TxID != "" && !strings.EqualFold(st.TxID, wantTx) {
				return 0
			}
			if st.Phase != updatePhaseApplying {
				// 替换已提交到 pending_start，守卫使命完成立即退出
				return 0
			}
		}
		exited, _ := pollProcessExit(*parentPID, 50*time.Millisecond)
		if !exited {
			continue
		}
		// 父进程在 applying 阶段异常退出/被强杀：等待片刻复核 WAL，若仍处于 applying 立即原子恢复旧版主 EXE 与全部文件！
		time.Sleep(50 * time.Millisecond)
		st2, err2 := readRollbackState(prevDir)
		if err2 != nil || st2.Phase != updatePhaseApplying {
			return 0
		}
		if wantTx != "" && st2.TxID != "" && !strings.EqualFold(st2.TxID, wantTx) {
			return 0
		}
		if rerr := restoreFromPrevious(cleanAppDir, prevDir, st2); rerr != nil {
			return 1
		}
		return 0
	}
	return 0
}

func runUpdaterWatchdog(args []string) int {
	fs := flag.NewFlagSet("updater-watchdog", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	appDir := fs.String("app-dir", "", "")
	dataDir := fs.String("data-dir", "", "")
	fromVer := fs.String("from", "", "")
	toVer := fs.String("to", "", "")
	txID := fs.String("tx-id", "", "")
	receiptPath := fs.String("receipt", "", "")
	pid := fs.Int("pid", 0, "")
	argsB64 := fs.String("args-b64", "", "")
	mustDeElevate := fs.Bool("must-deelevate", false, "")
	if err := fs.Parse(args); err != nil || *pid <= 0 || strings.TrimSpace(*appDir) == "" {
		return 0
	}
	var launchArgs []string
	if raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(*argsB64)); err == nil && len(raw) > 0 {
		_ = json.Unmarshal(raw, &launchArgs)
	}
	return watchUpdatedChildPID(filepath.Clean(*appDir), strings.TrimSpace(*dataDir), *fromVer, *toVer, strings.TrimSpace(*txID), strings.TrimSpace(*receiptPath), *pid, launchArgs, *mustDeElevate)
}

func watchUpdatedChildPID(cleanAppDir, cleanDataDir, fromVer, toVer, wantTxID, fallbackReceipt string, childPID int, launchArgs []string, mustDeElevate bool) int {
	prevDir := filepath.Join(cleanAppDir, updatePreviousDirName)
	selfExe, _ := os.Executable()
	selfInsidePrev := selfExe != "" && strings.HasPrefix(strings.ToLower(filepath.Clean(selfExe)), strings.ToLower(filepath.Clean(prevDir))+string(filepath.Separator))
	wantTx := strings.TrimSpace(wantTxID)

	currentState := func() (updateRollbackState, bool) {
		st, err := readRollbackState(prevDir)
		if err != nil {
			return updateRollbackState{
				TxID:              wantTx,
				Phase:             updatePhasePendingStart,
				FromVersion:       fromVer,
				ToVersion:         toVer,
				AppDir:            cleanAppDir,
				HealthReceiptPath: fallbackReceipt,
			}, !errors.Is(err, os.ErrNotExist)
		}
		if strings.TrimSpace(st.HealthReceiptPath) == "" {
			st.HealthReceiptPath = fallbackReceipt
		}
		return st, true
	}

	// 若目录中已开启另一笔不同 TxID 的新更新事务，说明本看门狗对应的旧事务早已结束，立刻退出绝不干扰新事务！
	isSuperseded := func(st updateRollbackState, exists bool) bool {
		return exists && wantTx != "" && strings.TrimSpace(st.TxID) != "" && !strings.EqualFold(strings.TrimSpace(st.TxID), wantTx)
	}

	checkHealthy := func() (healthy bool, superseded bool) {
		st, exists := currentState()
		if isSuperseded(st, exists) {
			return false, true
		}
		if !exists {
			return true, false
		}
		return isUpdateConfirmedHealthy(cleanAppDir, prevDir, cleanDataDir, st), false
	}

	cleanupAfterHealthy := func() {
		st, exists := currentState()
		if isSuperseded(st, exists) {
			return
		}
		cleanReceipt := strings.TrimSpace(st.HealthReceiptPath)
		if _, err := os.Stat(prevDir); err == nil {
			_ = writeHealthReceipt(filepath.Join(prevDir, updateHealthyMarkerName), toVer, st.TxID, cleanAppDir)
			statePath := filepath.Join(prevDir, updateStateFileName)
			stateRemoved := os.Remove(statePath) == nil
			if !stateRemoved {
				_, serr := os.Stat(statePath)
				stateRemoved = errors.Is(serr, os.ErrNotExist)
			}
			if selfInsidePrev {
				// 看门狗正从 prevDir 运行时保留自身与 healthy.ok（防止下次启动把残留自身误判为无 state.json 的未确认孤儿备份）
				healthyPath := filepath.Clean(filepath.Join(prevDir, updateHealthyMarkerName))
				if entries, rerr := os.ReadDir(prevDir); rerr == nil {
					for _, e := range entries {
						p := filepath.Clean(filepath.Join(prevDir, e.Name()))
						if strings.EqualFold(p, filepath.Clean(selfExe)) || strings.EqualFold(p, healthyPath) {
							continue
						}
						_ = os.RemoveAll(p)
					}
				}
			} else {
				aside := prevDir + ".removing-" + strconv.Itoa(os.Getpid()) + "-" + strconv.FormatInt(time.Now().UnixNano(), 10)
				if rerr := renameWithRetry(prevDir, aside); rerr == nil {
					_ = os.RemoveAll(aside)
				} else {
					_ = os.RemoveAll(prevDir)
				}
			}
			if stateRemoved && cleanReceipt != "" {
				_ = os.Remove(cleanReceipt)
			}
		} else if cleanReceipt != "" {
			_ = os.Remove(cleanReceipt)
		}
	}

	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		if healthy, superseded := checkHealthy(); superseded {
			return 0
		} else if healthy {
			cleanupAfterHealthy()
			return 0
		}
		exited, exitCode := pollProcessExit(childPID, 150*time.Millisecond)
		if !exited {
			continue
		}
		time.Sleep(120 * time.Millisecond)
		if healthy, superseded := checkHealthy(); superseded {
			return 0
		} else if healthy {
			cleanupAfterHealthy()
			return 0
		}
		if exitCode == 0 {
			if lockF, err := tryAcquireExclusiveFileLock(filepath.Join(prevDir, updateStartedLockName)); err == nil && lockF == nil {
				return 0
			} else if lockF != nil {
				_ = lockF.Close()
			}
		}
		// 再次复核事务归属后才允许回滚，杜绝上一笔事务的延迟看门狗误回滚新一笔事务！
		if stNow, existsNow := currentState(); isSuperseded(stNow, existsNow) || !existsNow {
			return 0
		}
		// 新版在健康确认前异常退出（包括 DLL 缺失 / 损坏 PE / init panic 未进入 main()）-> 立即回滚并按权安全拉回旧版！
		if err := rollbackFromActiveOldProcess(cleanAppDir, cleanDataDir, fromVer, toVer, launchArgs, mustDeElevate); err != nil {
			if errors.Is(err, ErrDeElevationFailed) {
				// 磁盘已完成安全回滚，但当前为提权看门狗且无法降权，拒绝拉起管理员 GUI，正常退出等待用户点击快捷方式启动旧版
				return 0
			}
			return 1
		}
		return 0
	}
	return 0
}

func runLocalInPlaceApply(args []string) int {
	fs := flag.NewFlagSet("updater-apply", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	stageDir := fs.String("stage", "", "")
	targetDir := fs.String("target", "", "")
	fromVer := fs.String("from", "", "")
	toVer := fs.String("to", "", "")
	dataDir := fs.String("data-dir", "", "")
	logPath := fs.String("log", "", "")
	relaunchExe := fs.String("relaunch-exe", "", "")
	relaunchWorkDir := fs.String("relaunch-workdir", "", "")
	parentPID := fs.Int("parent-pid", 0, "")
	handoffFile := fs.String("handoff-file", "", "")
	argsB64 := fs.String("args-b64", "", "")
	if err := fs.Parse(args); err != nil || strings.TrimSpace(*stageDir) == "" || strings.TrimSpace(*targetDir) == "" {
		return 2
	}
	if self, err := os.Executable(); err == nil {
		if _, err := os.Stat(filepath.Join(filepath.Dir(self), helperOwnerFileName)); err == nil {
			if err := claimOwnedHelper(self); err != nil {
				_ = writeElevatedHandoffHelper(*handoffFile, handoffHelperStateAborted)
				return 1
			}
		}
	}
	cleanTarget := filepath.Clean(*targetDir)
	cleanDataDir := strings.TrimSpace(*dataDir)

	var launchArgs []string
	if raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(*argsB64)); err == nil && len(raw) > 0 {
		_ = json.Unmarshal(raw, &launchArgs)
	}

	// 1. 先获取目录更新锁再放行父进程释放单实例锁退出，彻底消除交接期间并发双击抢跑窗口
	lock, err := waitForParentCommitAcquireLockAndExit(*parentPID, *handoffFile, cleanTarget, 0)
	if err != nil {
		appendUpdaterLog(*logPath, "local in-place apply aborted during handoff: %v", err)
		return 0
	}
	releasedLock := false
	releaseLock := func() {
		if !releasedLock && lock != nil {
			releasedLock = true
			lock.Release()
		}
	}
	defer releaseLock()
	defer func() {
		if p := strings.TrimSpace(*handoffFile); p != "" {
			_ = os.Remove(p)
			_ = os.Remove(handoffHelperPath(p))
		}
	}()

	// 2. 此时旧版主程序与全部 DLL 均已卸载，MoveFileExW(MOVEFILE_REPLACE_EXISTING) 单步零空窗原子覆盖！
	if _, err := ApplyInPlaceWithOptions(filepath.Clean(*stageDir), cleanTarget, *fromVer, *toVer, *logPath, InPlaceOptions{
		DataDir:         cleanDataDir,
		PreAcquiredLock: lock,
	}); err != nil {
		appendUpdaterLog(*logPath, "local in-place apply failed: %v", err)
		// 替换已回滚至旧版，重新拉起旧版避免用户窗口消失
		releaseLock()
		targetExe := strings.TrimSpace(*relaunchExe)
		if targetExe == "" {
			targetExe = filepath.Join(cleanTarget, "agent_deck.exe")
		}
		workDir := strings.TrimSpace(*relaunchWorkDir)
		if workDir == "" {
			workDir = cleanTarget
		}
		_, _ = relaunchGUIPID(targetExe, workDir, FilterRestartArgs(launchArgs), false)
		return 1
	}

	releaseLock()

	targetExe := strings.TrimSpace(*relaunchExe)
	if targetExe == "" {
		targetExe = filepath.Join(cleanTarget, "agent_deck.exe")
	}
	workDir := strings.TrimSpace(*relaunchWorkDir)
	if workDir == "" {
		workDir = cleanTarget
	}
	filtered := FilterRestartArgs(launchArgs)
	pid, lerr := relaunchGUIPID(targetExe, workDir, filtered, false)
	if lerr != nil {
		appendUpdaterLog(*logPath, "local apply relaunch failed, rolling back immediately: %v", lerr)
		if rbErr := rollbackFromActiveOldProcess(cleanTarget, cleanDataDir, *fromVer, *toVer, filtered, false); rbErr != nil {
			appendUpdaterLog(*logPath, "local apply immediate rollback failed: %v", rbErr)
			return 1
		}
		return 0
	}
	if *fromVer != "" && *toVer != "" && pid > 0 {
		txID := ""
		if st, serr := readRollbackState(filepath.Join(cleanTarget, updatePreviousDirName)); serr == nil {
			txID = strings.TrimSpace(st.TxID)
		}
		return watchUpdatedChildPID(cleanTarget, cleanDataDir, *fromVer, *toVer, txID, "", pid, filtered, false)
	}
	return 0
}

// isExeInsideTargetDir 判断可执行文件是否位于目标待更新安装目录（或其子目录）内。
func isExeInsideTargetDir(exePath, targetDir string) bool {
	cleanExe := filepath.Clean(strings.TrimSpace(exePath))
	cleanTarget := filepath.Clean(strings.TrimSpace(targetDir))
	if cleanExe == "" || cleanTarget == "" {
		return false
	}
	if sameDirectoryPath(filepath.Dir(cleanExe), cleanTarget) {
		return true
	}
	rel, err := filepath.Rel(cleanTarget, cleanExe)
	if err != nil {
		return false
	}
	rel = filepath.ToSlash(rel)
	return rel != ".." && !strings.HasPrefix(rel, "../") && !filepath.IsAbs(rel)
}

// reexecElevatedFromAdminTemp 当 UAC 提权助手由受保护目标目录内的主 EXE 启动时，
// 先把自身复制到仅管理员+SYSTEM可写的独立临时目录并拉起副本进程（带 --elevated-reexec），
// 原进程立即退出以彻底卸载 targetDir\agent_deck.exe 映像：
//   - 原位更新得以走单步零空窗 MoveFileExW(MOVEFILE_REPLACE_EXISTING)；
//   - 安装包兜底彻底消除 NSIS stop_instdir_instance.ps1 检出自身运行导致的自锁中止；
//   - 同时保持 UAC 提权目标始终是受保护只读目录内的可信主 EXE，零用户 TEMP 劫持风险。
func reexecElevatedFromAdminTemp(selfExe, targetDir, modeFlag string, rawArgs []string) (bool, error) {
	if !isExeInsideTargetDir(selfExe, targetDir) {
		return false, nil
	}
	cleanupStaleAdminExecDirs()
	execDir, err := createAdminOnlyTempDir("agent_deck_elev_exec_")
	if err != nil {
		return false, fmt.Errorf("create admin temp dir for elevated reexec: %w", err)
	}
	copiedExe := filepath.Join(execDir, "agent_deck_elevated_helper.exe")
	if err := copyOwnedHelper(selfExe, copiedExe); err != nil {
		_ = os.RemoveAll(execDir)
		return false, fmt.Errorf("copy elevated helper outside target dir: %w", err)
	}
	reexecArgs := make([]string, 0, len(rawArgs)+2)
	reexecArgs = append(reexecArgs, modeFlag, "--elevated-reexec")
	reexecArgs = append(reexecArgs, rawArgs...)
	cmd := exec.Command(copiedExe, reexecArgs...)
	cmd.Dir = execDir
	configureHiddenHelperProcess(cmd)
	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(execDir)
		return false, fmt.Errorf("spawn reexec elevated helper: %w", err)
	}
	_ = cmd.Process.Release()
	return true, nil
}

func runElevatedInPlaceApply(args []string) int {
	fs := flag.NewFlagSet("updater-elevated-apply", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	reexec := fs.Bool("elevated-reexec", false, "")
	archivePath := fs.String("archive", "", "")
	archiveKind := fs.String("archive-kind", "portable", "")
	expectedSHA := fs.String("expected-sha256", "", "")
	sigB64 := fs.String("signature", "", "")
	targetDir := fs.String("target", "", "")
	fromVer := fs.String("from", "", "")
	toVer := fs.String("to", "", "")
	dataDir := fs.String("data-dir", "", "")
	logPath := fs.String("log", "", "")
	relaunchExe := fs.String("relaunch-exe", "", "")
	relaunchWorkDir := fs.String("relaunch-workdir", "", "")
	parentPID := fs.Int("parent-pid", 0, "")
	handoffFile := fs.String("handoff-file", "", "")
	argsB64 := fs.String("args-b64", "", "")
	if err := fs.Parse(args); err != nil || strings.TrimSpace(*archivePath) == "" || strings.TrimSpace(*targetDir) == "" {
		return 2
	}
	cleanTarget := filepath.Clean(*targetDir)
	cleanDataDir := strings.TrimSpace(*dataDir)

	// 0. 若当前提权助手本身正从 targetDir 内运行，先复制到管理员私有临时目录重新拉起并立刻退出，彻底卸载待替换主 EXE！
	if !*reexec {
		if selfExe, serr := os.Executable(); serr == nil {
			reexeced, rerr := reexecElevatedFromAdminTemp(selfExe, cleanTarget, "--updater-elevated-apply", args)
			if rerr != nil {
				appendUpdaterLog(*logPath, "elevated helper self-reexec failed: %v", rerr)
				_ = writeElevatedHandoffHelper(*handoffFile, handoffHelperStateAborted)
				return 1
			}
			if reexeced {
				return 0
			}
		}
	} else {
		selfExe, err := os.Executable()
		if err != nil || claimOwnedHelper(selfExe) != nil {
			_ = writeElevatedHandoffHelper(*handoffFile, handoffHelperStateAborted)
			return 1
		}
	}

	var launchArgs []string
	if raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(*argsB64)); err == nil && len(raw) > 0 {
		_ = json.Unmarshal(raw, &launchArgs)
	}

	// 1. 两阶段提交 + 零空窗锁交接：在父进程释放单实例锁前先获取目录更新锁并通知 locked，随后严等父进程退出！
	lock, err := waitForParentCommitAcquireLockAndExit(*parentPID, *handoffFile, cleanTarget, 0)
	if err != nil {
		appendUpdaterLog(*logPath, "elevated in-place apply aborted during handoff: %v", err)
		return 0
	}
	releasedLock := false
	releaseLock := func() {
		if !releasedLock && lock != nil {
			releasedLock = true
			lock.Release()
		}
	}
	defer releaseLock()
	defer func() {
		if p := strings.TrimSpace(*handoffFile); p != "" {
			_ = os.Remove(p)
			_ = os.Remove(handoffHelperPath(p))
		}
	}()

	// 2. 在持续持有目录更新锁的情况下，于仅管理员+SYSTEM可写私有目录中复制原始归档并重验 SHA256 + Ed25519 签名（根除 TOCTOU 与并发抢跑）
	adminTmp, err := createAdminOnlyTempDir("agent_deck_elev_apply_")
	if err != nil {
		appendUpdaterLog(*logPath, "create admin-only temp dir failed: %v", err)
		return 1
	}
	defer os.RemoveAll(adminTmp)

	normKind := NormalizeAssetKind(*archiveKind)
	privateArchive := filepath.Join(adminTmp, "verified_payload"+pickExtForKind(normKind))
	if err := copyFileSynced(*archivePath, privateArchive); err != nil {
		appendUpdaterLog(*logPath, "copy archive to admin temp failed: %v", err)
		return 1
	}
	actualSHA, _, err := fileSHA256AndSize(privateArchive)
	if err != nil {
		appendUpdaterLog(*logPath, "hash private archive failed: %v", err)
		return 1
	}
	wantSHA := normalizeSHA256(*expectedSHA)
	if !isValidSHA256Hex(wantSHA) || !strings.EqualFold(actualSHA, wantSHA) {
		appendUpdaterLog(*logPath, "elevated archive SHA256 mismatch: want=%s got=%s", wantSHA, actualSHA)
		return 1
	}
	if verr := VerifyReleaseAssetSignature(*toVer, normKind, *fromVer, actualSHA, *sigB64, BuildUpdatePublicKey); verr != nil {
		appendUpdaterLog(*logPath, "elevated archive Ed25519 signature verification failed: %v", verr)
		return 1
	}

	// 3. 在管理员私有目录中由提权进程自行解压/应用差分并校验 PE 版本
	var stagedAppDir string
	if normKind == "delta" {
		stagedAppDir, err = PrepareStagedAppFromDeltaContext(context.Background(), privateArchive, *fromVer, *toVer, cleanTarget, filepath.Join(adminTmp, "stage"))
	} else {
		stagedAppDir, err = PrepareStagedAppFromZipContext(context.Background(), privateArchive, filepath.Join(adminTmp, "stage"), *toVer)
	}
	if err != nil {
		appendUpdaterLog(*logPath, "elevated prepare stage failed: %v", err)
		return 1
	}

	// 4. 复用已持有的更新锁执行单步零空窗替换（强制复制剥离源 ACL + 落位恢复受保护继承 ACL + 事务专属健康回执路径）
	if _, err := ApplyInPlaceWithOptions(stagedAppDir, cleanTarget, *fromVer, *toVer, *logPath, InPlaceOptions{
		ForceCopyStage:    true,
		ResetInheritedACL: true,
		DataDir:           cleanDataDir,
		PreAcquiredLock:   lock,
	}); err != nil {
		appendUpdaterLog(*logPath, "elevated in-place apply failed: %v", err)
		return 1
	}

	// 替换事务已提交落盘，释放目录更新锁以便新版启动
	releaseLock()

	// 5. 严格以普通用户令牌降权拉起新版 GUI：
	//    - 若仅为降权失败（ErrDeElevationFailed）：拒绝启动管理员 GUI，保留健康新版并退出 0；
	//    - 若为真实启动失败（可执行文件损坏/被杀软隔离/缺失等）：立刻原子回滚恢复旧版并尝试安全降权拉起旧版！
	targetExe := strings.TrimSpace(*relaunchExe)
	if targetExe == "" {
		targetExe = filepath.Join(cleanTarget, "agent_deck.exe")
	}
	workDir := strings.TrimSpace(*relaunchWorkDir)
	if workDir == "" {
		workDir = cleanTarget
	}
	filtered := FilterRestartArgs(launchArgs)
	pid, lerr := relaunchGUIPID(targetExe, workDir, filtered, true)
	if lerr != nil {
		if errors.Is(lerr, ErrDeElevationFailed) {
			appendUpdaterLog(*logPath, "elevated apply succeeded; skipped relaunch because de-elevation failed (refusing elevated GUI): %v", lerr)
			return 0
		}
		appendUpdaterLog(*logPath, "elevated apply relaunch failed (%v); rolling back immediately to v%s", lerr, *fromVer)
		if rbErr := rollbackFromActiveOldProcess(cleanTarget, cleanDataDir, *fromVer, *toVer, filtered, true); rbErr != nil {
			if errors.Is(rbErr, ErrDeElevationFailed) {
				appendUpdaterLog(*logPath, "elevated rollback restored disk cleanly; skipped elevated GUI relaunch: %v", rbErr)
				return 0
			}
			appendUpdaterLog(*logPath, "elevated immediate rollback failed: %v", rbErr)
			return 1
		}
		return 0
	}
	if *fromVer != "" && *toVer != "" && pid > 0 {
		txID := ""
		if st, serr := readRollbackState(filepath.Join(cleanTarget, updatePreviousDirName)); serr == nil {
			txID = strings.TrimSpace(st.TxID)
		}
		return watchUpdatedChildPID(cleanTarget, cleanDataDir, *fromVer, *toVer, txID, "", pid, filtered, true)
	}
	return 0
}

func runElevatedInstallerHelper(args []string) int {
	fs := flag.NewFlagSet("updater-elevated-installer", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	reexec := fs.Bool("elevated-reexec", false, "")
	installerPath := fs.String("installer", "", "")
	expectedSHA := fs.String("expected-sha256", "", "")
	sigB64 := fs.String("signature", "", "")
	toVer := fs.String("to", "", "")
	targetDir := fs.String("target", "", "")
	logPath := fs.String("log", "", "")
	relaunchExe := fs.String("relaunch-exe", "", "")
	relaunchWorkDir := fs.String("relaunch-workdir", "", "")
	parentPID := fs.Int("parent-pid", 0, "")
	handoffFile := fs.String("handoff-file", "", "")
	argsB64 := fs.String("args-b64", "", "")
	if err := fs.Parse(args); err != nil || strings.TrimSpace(*installerPath) == "" || strings.TrimSpace(*targetDir) == "" {
		return 2
	}
	cleanTarget := filepath.Clean(*targetDir)

	// 0. 先从目标安装目录脱离到管理员私有临时目录重新拉起并立刻退出，彻底消除 NSIS stop_instdir_instance.ps1 自锁！
	if !*reexec {
		if selfExe, serr := os.Executable(); serr == nil {
			reexeced, rerr := reexecElevatedFromAdminTemp(selfExe, cleanTarget, "--updater-elevated-installer", args)
			if rerr != nil {
				appendUpdaterLog(*logPath, "elevated installer helper self-reexec failed: %v", rerr)
				_ = writeElevatedHandoffHelper(*handoffFile, handoffHelperStateAborted)
				return 1
			}
			if reexeced {
				return 0
			}
		}
	} else {
		selfExe, err := os.Executable()
		if err != nil || claimOwnedHelper(selfExe) != nil {
			_ = writeElevatedHandoffHelper(*handoffFile, handoffHelperStateAborted)
			return 1
		}
	}

	var launchArgs []string
	if raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(*argsB64)); err == nil && len(raw) > 0 {
		_ = json.Unmarshal(raw, &launchArgs)
	}

	lock, err := waitForParentCommitAcquireLockAndExit(*parentPID, *handoffFile, cleanTarget, 0)
	if err != nil {
		appendUpdaterLog(*logPath, "elevated installer aborted during handoff: %v", err)
		return 0
	}
	releasedLock := false
	releaseLock := func() {
		if !releasedLock && lock != nil {
			releasedLock = true
			lock.Release()
		}
	}
	defer releaseLock()
	defer func() {
		if p := strings.TrimSpace(*handoffFile); p != "" {
			_ = os.Remove(p)
			_ = os.Remove(handoffHelperPath(p))
		}
	}()

	// 复制安装包至仅管理员可写的私有目录后重算 SHA256 + Ed25519 验签（消除 TOCTOU）
	adminTmp, err := createAdminOnlyTempDir("agent_deck_elev_inst_")
	if err != nil {
		appendUpdaterLog(*logPath, "create admin temp dir for installer failed: %v", err)
		return 1
	}
	defer os.RemoveAll(adminTmp)

	privateInstaller := filepath.Join(adminTmp, "agent_deck_setup_verified.exe")
	if err := copyFileSynced(*installerPath, privateInstaller); err != nil {
		appendUpdaterLog(*logPath, "copy installer to admin temp failed: %v", err)
		return 1
	}
	actualSHA, _, err := fileSHA256AndSize(privateInstaller)
	if err != nil {
		appendUpdaterLog(*logPath, "hash private installer failed: %v", err)
		return 1
	}
	wantSHA := normalizeSHA256(*expectedSHA)
	if !isValidSHA256Hex(wantSHA) || !strings.EqualFold(actualSHA, wantSHA) {
		appendUpdaterLog(*logPath, "elevated installer SHA256 mismatch: want=%s got=%s", wantSHA, actualSHA)
		return 1
	}
	if verr := VerifyReleaseAssetSignature(*toVer, "installer", "", actualSHA, *sigB64, BuildUpdatePublicKey); verr != nil {
		appendUpdaterLog(*logPath, "elevated installer Ed25519 signature verification failed: %v", verr)
		return 1
	}

	if err := runSilentNSISInstallerToDir(privateInstaller, cleanTarget); err != nil {
		appendUpdaterLog(*logPath, "elevated silent NSIS installer failed: %v", err)
		return 1
	}
	releaseLock()

	targetExe := strings.TrimSpace(*relaunchExe)
	if targetExe == "" {
		targetExe = filepath.Join(cleanTarget, "agent_deck.exe")
	}
	workDir := strings.TrimSpace(*relaunchWorkDir)
	if workDir == "" {
		workDir = cleanTarget
	}
	if _, err := relaunchGUIPID(targetExe, workDir, FilterRestartArgs(launchArgs), true); err != nil {
		appendUpdaterLog(*logPath, "elevated installer succeeded; skipped relaunch: %v", err)
	}
	return 0
}

func pickExtForKind(kind string) string {
	switch NormalizeAssetKind(kind) {
	case "delta":
		return ".delta"
	case "installer":
		return ".exe"
	default:
		return ".zip"
	}
}

// RelaunchSelf 直接启动目标可执行文件（透传过滤后的原参数并附加 --relaunch-wait 以便平滑接管单实例锁），零外部脚本。
func RelaunchSelf(exePath, workDir string, launchArgs []string) error {
	_, err := relaunchGUIPID(exePath, workDir, FilterRestartArgs(launchArgs), false)
	return err
}

func relaunchWithExactArgs(exePath, workDir string, launchArgs []string) error {
	_, err := relaunchWithExactArgsPID(exePath, workDir, launchArgs)
	return err
}

func relaunchWithExactArgsPID(exePath, workDir string, launchArgs []string) (int, error) {
	args := append([]string(nil), launchArgs...)
	hasWait := false
	for _, a := range args {
		if a == "--relaunch-wait" || a == "-relaunch-wait" {
			hasWait = true
			break
		}
	}
	if !hasWait {
		args = append(args, "--relaunch-wait")
	}
	cmd := exec.Command(exePath, args...)
	if strings.TrimSpace(workDir) != "" {
		cmd.Dir = workDir
	} else {
		cmd.Dir = filepath.Dir(exePath)
	}
	configureDetachedRelaunch(cmd)
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	return pid, nil
}

// IsRolledBackVersion 检查指定版本是否曾因启动崩溃被自动回滚拉黑（避免反复自动推送同一坏版本）。
func IsRolledBackVersion(dataDir, version string) bool {
	notice, ok := readRolledBackNotice(dataDir)
	if !ok || strings.TrimSpace(notice.RolledBackVersion) == "" {
		return false
	}
	return CompareVersions(version, notice.RolledBackVersion) == 0
}

// ConsumeRolledBackNotice 读取并标记一次未展示的自动回滚提示记录。
func ConsumeRolledBackNotice(dataDir string) (RolledBackNotice, bool) {
	notice, ok := readRolledBackNotice(dataDir)
	if !ok || notice.Notified || strings.TrimSpace(notice.RolledBackVersion) == "" {
		return RolledBackNotice{}, false
	}
	notice.Notified = true
	_ = writeRolledBackNotice(dataDir, notice)
	return notice, true
}

// CleanupStaleUpdateStages 清理 tempDir 下过期且明确属于 AgentDeck 更新器的暂存目录。
// 严格校验 .agent_deck_update_stage.json 归属标记并拒绝符号链接/Junction，绝不误删用户同名目录。
func CleanupStaleUpdateStages(tempDir, keepVersion string, maxAge time.Duration) {
	if strings.TrimSpace(tempDir) == "" {
		return
	}
	keepStagePrefix := ""
	keepCacheName := ""
	if v := strings.TrimPrefix(strings.TrimSpace(keepVersion), "v"); v != "" {
		keepStagePrefix = "update_stage_" + v
		keepCacheName = "update_cache_" + v
	}
	entries, err := os.ReadDir(tempDir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-maxAge)
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || (!strings.HasPrefix(name, "update_stage_") && !strings.HasPrefix(name, "update_cache_") && !strings.HasPrefix(name, "update_helper_")) {
			continue
		}
		if keepStagePrefix != "" && (strings.EqualFold(name, keepStagePrefix) || strings.HasPrefix(strings.ToLower(name), strings.ToLower(keepStagePrefix)+"_")) {
			continue
		}
		if keepCacheName != "" && strings.EqualFold(name, keepCacheName) {
			continue
		}
		fullPath := filepath.Join(tempDir, name)
		if strings.HasPrefix(name, "update_helper_") {
			cleanupOwnedHelperDir(fullPath, cutoff)
			continue
		}
		if !isOwnedStageDir(fullPath) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if maxAge <= 0 || info.ModTime().Before(cutoff) {
			_ = os.RemoveAll(fullPath)
		}
	}
}

func cleanupResidualUpdateDirs(appDir string) {
	entries, err := os.ReadDir(appDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, updatePreviousDirName+".removing-") ||
			strings.HasPrefix(name, ".update_failed-") ||
			strings.HasPrefix(name, ".update_staging_") {
			_ = os.RemoveAll(filepath.Join(appDir, name))
		}
	}
}

func appendUpdaterLog(logPath, format string, args ...any) {
	if strings.TrimSpace(logPath) == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(logPath), 0o755)
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(f, "%s [updater] %s\n", time.Now().UTC().Format(time.RFC3339), fmt.Sprintf(format, args...))
	_ = f.Close()
}

func readManagedFilesManifest(appDir string) []string {
	raw, err := os.ReadFile(filepath.Join(appDir, managedFilesManifestName))
	if err != nil {
		return nil
	}
	var m managedFilesManifest
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	return m.Files
}

func writeManagedFilesManifest(appDir, version string, files []string) error {
	raw, err := json.MarshalIndent(managedFilesManifest{Version: version, Files: files}, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(appDir, managedFilesManifestName+".tmp")
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o644); err != nil {
		return err
	}
	return renameWithRetry(tmp, filepath.Join(appDir, managedFilesManifestName))
}

// inspectRollbackDir 严格区分“无历史更新事务”与“WAL 损坏/不可读/孤儿未确认备份”：
//   - state.json 不存在且 prevDir 不存在或含 healthy.ok 且无异常残留 -> (zero, false, nil)；
//   - state.json 存在但读取失败、JSON 损坏或缺少版本号 -> (zero, true, err)，调用方严禁忽略或删除备份；
//   - state.json 不存在但 prevDir 中仍存在未确认健康的备份文件或 state.json.tmp -> (zero, true, err)，同样保护备份不覆盖。
func inspectRollbackDir(prevDir string) (updateRollbackState, bool, error) {
	var st updateRollbackState
	statePath := filepath.Join(prevDir, updateStateFileName)
	raw, err := os.ReadFile(statePath)
	if err == nil {
		if jerr := json.Unmarshal(raw, &st); jerr != nil {
			return st, true, fmt.Errorf("corrupted rollback WAL %s: %w", statePath, jerr)
		}
		if strings.TrimSpace(st.ToVersion) == "" {
			return st, true, fmt.Errorf("invalid rollback WAL %s: empty target version", statePath)
		}
		if strings.TrimSpace(st.Phase) == "" {
			st.Phase = updatePhasePendingStart
		}
		return st, true, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return st, true, fmt.Errorf("read rollback WAL %s: %w", statePath, err)
	}
	fi, derr := os.Stat(prevDir)
	if derr != nil {
		if errors.Is(derr, os.ErrNotExist) {
			return st, false, nil
		}
		return st, true, fmt.Errorf("stat rollback directory %s: %w", prevDir, derr)
	}
	if !fi.IsDir() {
		return st, true, fmt.Errorf("rollback path %s is not a directory", prevDir)
	}
	// 若已存在 healthy.ok 且无 state.json，表示此前已健康确认并在看门狗清理中留下自身占用残余，可安全视为无未完成事务
	if _, herr := os.Stat(filepath.Join(prevDir, updateHealthyMarkerName)); herr == nil {
		return st, false, nil
	}
	// 检查是否存在未确认的备份文件或写盘中断留下的 state.json.tmp
	hasUnconfirmedContent := false
	if _, terr := os.Stat(statePath + ".tmp"); terr == nil {
		hasUnconfirmedContent = true
	}
	if !hasUnconfirmedContent {
		_ = filepath.WalkDir(prevDir, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil || d.IsDir() || !d.Type().IsRegular() {
				return nil
			}
			rel, rerr := filepath.Rel(prevDir, p)
			if rerr != nil {
				return nil
			}
			if !isRollbackMetaFile(filepath.ToSlash(rel)) {
				hasUnconfirmedContent = true
				return fs.SkipAll
			}
			return nil
		})
	}
	if hasUnconfirmedContent {
		return st, true, fmt.Errorf("incomplete rollback directory %s missing %s", prevDir, updateStateFileName)
	}
	return st, false, nil
}

func readRollbackState(prevDir string) (updateRollbackState, error) {
	var st updateRollbackState
	raw, err := os.ReadFile(filepath.Join(prevDir, updateStateFileName))
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return st, err
	}
	if strings.TrimSpace(st.ToVersion) == "" {
		return st, errors.New("empty rollback state version")
	}
	if strings.TrimSpace(st.Phase) == "" {
		st.Phase = updatePhasePendingStart
	}
	return st, nil
}

func writeRollbackState(prevDir string, st updateRollbackState) error {
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	dst := filepath.Join(prevDir, updateStateFileName)
	tmp := dst + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(raw, '\n')); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return renameWithRetry(tmp, dst)
}

func readRolledBackNotice(dataDir string) (RolledBackNotice, bool) {
	if strings.TrimSpace(dataDir) == "" {
		return RolledBackNotice{}, false
	}
	raw, err := os.ReadFile(filepath.Join(dataDir, filepath.FromSlash(rolledBackStateRelPath)))
	if err != nil {
		return RolledBackNotice{}, false
	}
	var n RolledBackNotice
	if json.Unmarshal(raw, &n) != nil {
		return RolledBackNotice{}, false
	}
	return n, true
}

func writeRolledBackNotice(dataDir string, n RolledBackNotice) error {
	p := filepath.Join(dataDir, filepath.FromSlash(rolledBackStateRelPath))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(n, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o644); err != nil {
		return err
	}
	return renameWithRetry(tmp, p)
}

func filesHaveSameSHA256(a, b string) (bool, error) {
	ia, err := os.Stat(a)
	if err != nil {
		return false, err
	}
	ib, err := os.Stat(b)
	if err != nil {
		return false, err
	}
	if ia.Size() != ib.Size() {
		return false, nil
	}
	sa, _, err := fileSHA256AndSize(a)
	if err != nil {
		return false, err
	}
	sb, _, err := fileSHA256AndSize(b)
	if err != nil {
		return false, err
	}
	return strings.EqualFold(sa, sb), nil
}

func copyOrMoveToSameVolume(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	} else if !isCrossDeviceErr(err) {
		if err2 := renameWithRetry(src, dst); err2 == nil {
			return nil
		}
	}
	return copyFileSynced(src, dst)
}

// copyFileAtomicWithSHA256 先将 src 复制到 dst+".bak.tmp" 并同步落盘、边写边算 SHA256，
// 完整写盘成功后再原子改名到最终路径 dst，彻底杜绝复制途中崩溃留下半截备份文件。
func copyFileAtomicWithSHA256(src, dst string) (string, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	info, err := in.Stat()
	if err != nil {
		_ = in.Close()
		return "", err
	}
	perm := info.Mode().Perm()
	if perm == 0 {
		perm = 0o644
	}
	tmp := dst + ".bak.tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, perm)
	if err != nil {
		_ = in.Close()
		return "", err
	}
	h := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(out, h), in)
	_ = in.Close()
	if copyErr == nil {
		copyErr = out.Sync()
	}
	if closeErr := out.Close(); copyErr == nil {
		copyErr = closeErr
	}
	if copyErr != nil {
		_ = os.Remove(tmp)
		return "", copyErr
	}
	if err := atomicMoveReplaceFn(tmp, dst); err != nil {
		if rerr := renameWithRetry(tmp, dst); rerr != nil {
			_ = os.Remove(tmp)
			return "", rerr
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func copyFileSynced(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	info, err := in.Stat()
	if err != nil {
		_ = in.Close()
		return err
	}
	perm := info.Mode().Perm()
	if perm == 0 {
		perm = 0o644
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, perm)
	if err != nil {
		_ = in.Close()
		return err
	}
	_, copyErr := io.Copy(out, in)
	_ = in.Close()
	if copyErr == nil {
		copyErr = out.Sync()
	}
	if closeErr := out.Close(); copyErr == nil {
		copyErr = closeErr
	}
	if copyErr != nil {
		_ = os.Remove(dst)
		return copyErr
	}
	return nil
}

func renameFastRetry(oldPath, newPath string) error {
	for _, delay := range []time.Duration{10 * time.Millisecond, 20 * time.Millisecond, 40 * time.Millisecond, 60 * time.Millisecond} {
		err := os.Rename(oldPath, newPath)
		if err == nil {
			return nil
		}
		if isCrossDeviceErr(err) {
			return err
		}
		time.Sleep(delay)
	}
	return os.Rename(oldPath, newPath)
}

func renameWithRetry(oldPath, newPath string) error {
	var lastErr error
	delay := 40 * time.Millisecond
	for attempt := 0; attempt < 8; attempt++ {
		if err := os.Rename(oldPath, newPath); err == nil {
			return nil
		} else {
			lastErr = err
			if isCrossDeviceErr(err) {
				return err
			}
		}
		time.Sleep(delay)
		delay = min(delay*2, 600*time.Millisecond)
	}
	return lastErr
}
