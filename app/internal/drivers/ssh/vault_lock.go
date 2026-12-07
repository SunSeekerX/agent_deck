package sshcore

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/kit/i18n"
	"golang.org/x/crypto/scrypt"
)

const (
	vaultMetaMasterPWHashKey = "master_pw_hash"
	vaultMetaIdleMinsKey     = "master_lock_idle_mins"

	vaultScryptN      = 32768
	vaultScryptR      = 8
	vaultScryptP      = 1
	vaultScryptKeyLen = 32
	vaultScryptSaltSz = 16

	minMasterPasswordLen = 4
	maxIdleLockMinutes   = 24 * 60
)

type scryptHashRecord struct {
	n    int
	r    int
	p    int
	salt []byte
	hash []byte
}

// VaultLockManager 管理 SSH 凭据保险库的可选主密码锁屏与空闲自动锁定策略
type VaultLockManager struct {
	mu            sync.Mutex
	enabled       bool
	locked        bool
	rec           scryptHashRecord
	idleMins      int
	lastActivity  time.Time
	nowFn         func() time.Time
	connectionSeq uint64
	connections   map[uint64]context.CancelFunc
}

// NewVaultLockManager 从 Store 加载主密码哈希与空闲锁屏配置（默认未启用且未锁定）
func NewVaultLockManager(store *Store) *VaultLockManager {
	m := &VaultLockManager{
		lastActivity: time.Now(),
		nowFn:        time.Now,
	}
	if store == nil {
		return m
	}
	if rawHash, ok, err := store.GetVaultMeta(vaultMetaMasterPWHashKey); err == nil && ok && strings.TrimSpace(rawHash) != "" {
		if rec, parsed := parseScryptHashRecord(rawHash); parsed {
			m.enabled = true
			m.locked = true
			m.rec = rec
		}
	}
	if rawIdle, ok, err := store.GetVaultMeta(vaultMetaIdleMinsKey); err == nil && ok {
		if mins, perr := strconv.Atoi(strings.TrimSpace(rawIdle)); perr == nil {
			m.idleMins = clampIdleMinutes(mins)
		}
	}
	return m
}

func (m *VaultLockManager) now() time.Time {
	if m.nowFn != nil {
		return m.nowFn()
	}
	return time.Now()
}

// IsEnabled 返回是否已启用主密码保护（默认 false）
func (m *VaultLockManager) IsEnabled() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.enabled
}

// IsLocked 返回当前工作台是否处于锁屏状态（默认 false）
func (m *VaultLockManager) IsLocked() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.enabled && m.locked
}

// SetupPassword 启用或重置主密码及空闲自动锁屏分钟数（持久化 scrypt 哈希）
func (m *VaultLockManager) SetupPassword(store *Store, pw string, idleMins int) error {
	if len(pw) < minMasterPasswordLen {
		return i18n.NewError("t_err_ssh_vault_pw_too_short", "Master password must be at least {min} characters", i18n.Args{"min": minMasterPasswordLen}, nil)
	}
	rec, encoded, err := deriveScryptHashRecord(pw)
	if err != nil {
		return err
	}
	idleMins = clampIdleMinutes(idleMins)
	if store != nil {
		if err := store.SetVaultMeta(vaultMetaMasterPWHashKey, encoded); err != nil {
			return err
		}
		if err := store.SetVaultMeta(vaultMetaIdleMinsKey, strconv.Itoa(idleMins)); err != nil {
			return err
		}
	}

	m.mu.Lock()
	wipeScryptRecord(&m.rec)
	m.enabled = true
	m.locked = false
	m.rec = rec
	m.idleMins = idleMins
	m.lastActivity = m.now()
	m.mu.Unlock()
	return nil
}

// ChangePassword 校验旧主密码后更新为新主密码并持久化
func (m *VaultLockManager) ChangePassword(store *Store, oldPw, newPw string) error {
	m.mu.Lock()
	enabled := m.enabled
	curRec := cloneScryptRecord(m.rec)
	m.mu.Unlock()

	if !enabled {
		return i18n.NewError("t_err_ssh_vault_lock_not_enabled", "Master password lock is not enabled", nil, nil)
	}
	if !verifyScryptPassword(curRec, oldPw) {
		return i18n.NewError("t_err_ssh_vault_pw_invalid", "Master password is incorrect", nil, nil)
	}
	if len(newPw) < minMasterPasswordLen {
		return i18n.NewError("t_err_ssh_vault_pw_too_short", "Master password must be at least {min} characters", i18n.Args{"min": minMasterPasswordLen}, nil)
	}

	nextRec, encoded, err := deriveScryptHashRecord(newPw)
	if err != nil {
		return err
	}
	if store != nil {
		if err := store.SetVaultMeta(vaultMetaMasterPWHashKey, encoded); err != nil {
			return err
		}
	}

	m.mu.Lock()
	wipeScryptRecord(&m.rec)
	m.rec = nextRec
	m.lastActivity = m.now()
	m.mu.Unlock()
	return nil
}

// DisablePassword 校验当前主密码后移除主密码保护并恢复免密状态
func (m *VaultLockManager) DisablePassword(store *Store, pw string) error {
	m.mu.Lock()
	enabled := m.enabled
	curRec := cloneScryptRecord(m.rec)
	m.mu.Unlock()

	if !enabled {
		return nil
	}
	if !verifyScryptPassword(curRec, pw) {
		return i18n.NewError("t_err_ssh_vault_pw_invalid", "Master password is incorrect", nil, nil)
	}
	if store != nil {
		if err := store.DeleteVaultMeta(vaultMetaMasterPWHashKey); err != nil {
			return err
		}
		if err := store.DeleteVaultMeta(vaultMetaIdleMinsKey); err != nil {
			return err
		}
	}

	m.mu.Lock()
	wipeScryptRecord(&m.rec)
	m.enabled = false
	m.locked = false
	m.idleMins = 0
	m.mu.Unlock()
	return nil
}

// Lock 立即锁定保险库（仅在已启用主密码时生效）
func (m *VaultLockManager) Lock() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.enabled {
		m.locked = true
		m.cancelConnectionsLocked()
	}
}

// Unlock 使用主密码尝试解锁，校验通过返回 true 并刷新活跃时间
func (m *VaultLockManager) Unlock(pw string) bool {
	m.mu.Lock()
	if !m.enabled {
		m.locked = false
		m.mu.Unlock()
		return true
	}
	curRec := cloneScryptRecord(m.rec)
	m.mu.Unlock()

	if !verifyScryptPassword(curRec, pw) {
		return false
	}

	m.mu.Lock()
	if m.enabled {
		m.locked = false
		m.lastActivity = m.now()
	}
	m.mu.Unlock()
	return true
}

// TouchActivity 记录一次用户交互活动，重置空闲自动锁屏计时起点
func (m *VaultLockManager) TouchActivity() {
	m.mu.Lock()
	m.lastActivity = m.now()
	m.mu.Unlock()
}

// CheckIdleLock 检查是否超出空闲阈值，若超限则自动进入锁屏状态并返回 true
func (m *VaultLockManager) CheckIdleLock() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.enabled {
		return false
	}
	if m.locked {
		return true
	}
	if m.idleMins <= 0 {
		return false
	}
	if m.now().Sub(m.lastActivity) >= time.Duration(m.idleMins)*time.Minute {
		m.locked = true
		m.cancelConnectionsLocked()
		return true
	}
	return false
}

// ConnectionContext cancels pending connection work synchronously when the vault locks.
func (m *VaultLockManager) ConnectionContext(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	if m == nil {
		return ctx, cancel
	}
	m.mu.Lock()
	if m.enabled && m.locked {
		m.mu.Unlock()
		cancel()
		return ctx, cancel
	}
	if m.connections == nil {
		m.connections = make(map[uint64]context.CancelFunc)
	}
	m.connectionSeq++
	id := m.connectionSeq
	m.connections[id] = cancel
	m.mu.Unlock()
	return ctx, func() {
		cancel()
		m.mu.Lock()
		delete(m.connections, id)
		m.mu.Unlock()
	}
}

func (m *VaultLockManager) cancelConnectionsLocked() {
	for _, cancel := range m.connections {
		cancel()
	}
	clear(m.connections)
}

// IdleMinutes 返回当前配置的空闲自动锁屏分钟数（0 表示不自动锁屏）
func (m *VaultLockManager) IdleMinutes() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.idleMins
}

// SetIdleMinutes 更新并持久化空闲自动锁屏分钟数
func (m *VaultLockManager) SetIdleMinutes(store *Store, mins int) error {
	mins = clampIdleMinutes(mins)
	if store != nil {
		if err := store.SetVaultMeta(vaultMetaIdleMinsKey, strconv.Itoa(mins)); err != nil {
			return err
		}
	}
	m.mu.Lock()
	m.idleMins = mins
	m.lastActivity = m.now()
	m.mu.Unlock()
	return nil
}

func clampIdleMinutes(mins int) int {
	if mins < 0 {
		return 0
	}
	if mins > maxIdleLockMinutes {
		return maxIdleLockMinutes
	}
	return mins
}

func deriveScryptHashRecord(pw string) (scryptHashRecord, string, error) {
	salt := make([]byte, vaultScryptSaltSz)
	if _, err := rand.Read(salt); err != nil {
		return scryptHashRecord{}, "", err
	}
	derived, err := scrypt.Key([]byte(pw), salt, vaultScryptN, vaultScryptR, vaultScryptP, vaultScryptKeyLen)
	if err != nil {
		return scryptHashRecord{}, "", err
	}
	rec := scryptHashRecord{
		n:    vaultScryptN,
		r:    vaultScryptR,
		p:    vaultScryptP,
		salt: salt,
		hash: derived,
	}
	encoded := fmt.Sprintf("scrypt:%d:%d:%d:%s:%s", rec.n, rec.r, rec.p, hex.EncodeToString(salt), hex.EncodeToString(derived))
	return rec, encoded, nil
}

func parseScryptHashRecord(raw string) (scryptHashRecord, bool) {
	parts := strings.Split(strings.TrimSpace(raw), ":")
	if len(parts) != 6 || parts[0] != "scrypt" {
		return scryptHashRecord{}, false
	}
	n, errN := strconv.Atoi(parts[1])
	r, errR := strconv.Atoi(parts[2])
	p, errP := strconv.Atoi(parts[3])
	if errN != nil || errR != nil || errP != nil {
		return scryptHashRecord{}, false
	}
	if n < 1024 || n > 1<<20 || (n&(n-1)) != 0 || r < 1 || r > 32 || p < 1 || p > 16 {
		return scryptHashRecord{}, false
	}
	salt, errS := hex.DecodeString(parts[4])
	hash, errH := hex.DecodeString(parts[5])
	if errS != nil || errH != nil || len(salt) < 8 || len(hash) < 16 {
		return scryptHashRecord{}, false
	}
	return scryptHashRecord{
		n:    n,
		r:    r,
		p:    p,
		salt: salt,
		hash: hash,
	}, true
}

func verifyScryptPassword(rec scryptHashRecord, pw string) bool {
	if len(rec.salt) == 0 || len(rec.hash) == 0 || rec.n <= 0 || rec.r <= 0 || rec.p <= 0 {
		return false
	}
	derived, err := scrypt.Key([]byte(pw), rec.salt, rec.n, rec.r, rec.p, len(rec.hash))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(derived, rec.hash) == 1
}

func cloneScryptRecord(rec scryptHashRecord) scryptHashRecord {
	out := scryptHashRecord{n: rec.n, r: rec.r, p: rec.p}
	if len(rec.salt) > 0 {
		out.salt = append([]byte(nil), rec.salt...)
	}
	if len(rec.hash) > 0 {
		out.hash = append([]byte(nil), rec.hash...)
	}
	return out
}

func wipeScryptRecord(rec *scryptHashRecord) {
	if rec == nil {
		return
	}
	for i := range rec.salt {
		rec.salt[i] = 0
	}
	for i := range rec.hash {
		rec.hash[i] = 0
	}
	*rec = scryptHashRecord{}
}
