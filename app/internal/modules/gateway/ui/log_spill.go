package ui

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"agent_deck/internal/core/model"
	"agent_deck/internal/core/storage"
)

var (
	gwLogEventIDOnce   sync.Once
	gwLogEventIDPrefix string
	gwLogEventIDSeq    atomic.Uint64
)

func nextGatewayLogEventID() string {
	gwLogEventIDOnce.Do(func() {
		var rnd [12]byte
		if _, err := rand.Read(rnd[:]); err == nil {
			gwLogEventIDPrefix = hex.EncodeToString(rnd[:])
		} else {
			gwLogEventIDPrefix = strconv.FormatInt(time.Now().UnixNano(), 36)
		}
	})
	seq := gwLogEventIDSeq.Add(1)
	return "gwe_" + gwLogEventIDPrefix + "_" + strconv.FormatUint(seq, 36)
}

func ensureGatewayLogEventID(row *model.GatewayLogRow) {
	if row != nil && row.EventID == "" {
		row.EventID = nextGatewayLogEventID()
	}
}

func ensureGatewayLogEventIDsCopy(rows []model.GatewayLogRow) []model.GatewayLogRow {
	if len(rows) == 0 {
		return nil
	}
	out := make([]model.GatewayLogRow, len(rows))
	copy(out, rows)
	for i := range out {
		if out[i].EventID == "" {
			out[i].EventID = nextGatewayLogEventID()
		}
	}
	return out
}

func ensureGatewayLogChunkEventIDs(chunk []model.GatewayLogRow) []model.GatewayLogRow {
	missing := false
	for i := range chunk {
		if chunk[i].EventID == "" {
			missing = true
			break
		}
	}
	if !missing {
		return chunk
	}
	return ensureGatewayLogEventIDsCopy(chunk)
}

const (
	// gwLogSpillNamespace 为网关慢写日志溢写队列独占的 Pebble KV 命名空间。
	gwLogSpillNamespace = "gw_log_spill"
	// gwLogSpillMetaKey 存储 FIFO 溢写队列的 head/tail 单调游标元数据。
	gwLogSpillMetaKey = "meta"
	// gwLogSpillKeyPrefix 为有序批次键前缀（单调递增序号格式化为 20 位零填充整数）。
	gwLogSpillKeyPrefix = "gw_log_spill:"
	// gwLogSpillInitialSeq 预留低位序号空间，使极端超时退出时能无冲突将更早的局部批次插回队首。
	gwLogSpillInitialSeq uint64 = 1024
)

// gwLogSpillBackend 抽象可插拔的持久化日志溢写队列，默认由基于本地 Pebble KV 的 pebbleLogSpillQueue 实现。
type gwLogSpillBackend interface {
	EnqueueBatch(rows []model.GatewayLogRow) error
	EnqueueFront(rows []model.GatewayLogRow) error
	PeekOldest() (seq uint64, rows []model.GatewayLogRow, ok bool, err error)
	AckOldest(seq uint64) error
	HasPending() bool
	PendingBatches() uint64
}

type pebbleSpillMeta struct {
	Head uint64 `json:"head"`
	Tail uint64 `json:"tail"`
}

func formatGatewayLogSpillKey(seq uint64) string {
	return fmt.Sprintf("%s%020d", gwLogSpillKeyPrefix, seq)
}

// pebbleLogSpillQueue 基于本地 Pebble KV 实现 FIFO 无损持久化日志溢写队列。
// 采用单调 head/tail 游标 + zstd 压缩批次存储 + 同步刷盘元数据，重启后可自动续排并自愈未提交尾批。
type pebbleLogSpillQueue struct {
	kv      *storage.KVStore
	mu      sync.Mutex
	head    uint64
	tail    uint64
	pending atomic.Uint64
}

func newPebbleLogSpillQueue(kv *storage.KVStore) *pebbleLogSpillQueue {
	if kv == nil {
		return nil
	}
	q := &pebbleLogSpillQueue{
		kv:   kv,
		head: gwLogSpillInitialSeq,
		tail: gwLogSpillInitialSeq,
	}
	q.recoverFromKV()
	return q
}

func (q *pebbleLogSpillQueue) recoverFromKV() {
	if q == nil || q.kv == nil {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()

	if raw, ok, err := q.kv.Get(gwLogSpillNamespace, gwLogSpillMetaKey); err == nil && ok {
		var meta pebbleSpillMeta
		if json.Unmarshal(raw, &meta) == nil && meta.Tail >= meta.Head {
			q.head = meta.Head
			q.tail = meta.Tail
		}
	}

	// 崩溃自愈：若上次写入批次键后、刷写 meta 前进程中断，向前探测尚未计入 tail 的完整尾批。
	advanced := false
	const maxForwardProbe = 4096
	for probed := 0; probed < maxForwardProbe; probed++ {
		if _, found, err := q.kv.Get(gwLogSpillNamespace, formatGatewayLogSpillKey(q.tail)); err == nil && found {
			q.tail++
			advanced = true
			continue
		}
		break
	}

	if advanced {
		_ = q.saveMetaLocked(true)
	}
	q.syncPendingLocked()
}

func (q *pebbleLogSpillQueue) syncPendingLocked() {
	if q.tail > q.head {
		q.pending.Store(q.tail - q.head)
	} else {
		q.pending.Store(0)
	}
}

func (q *pebbleLogSpillQueue) saveMetaLocked(syncDisk bool) error {
	raw, err := json.Marshal(pebbleSpillMeta{
		Head: q.head,
		Tail: q.tail,
	})
	if err != nil {
		return err
	}
	if syncDisk {
		return q.kv.PutSync(gwLogSpillNamespace, gwLogSpillMetaKey, raw)
	}
	return q.kv.Put(gwLogSpillNamespace, gwLogSpillMetaKey, raw)
}

// EnqueueBatch 将一批日志按最大单批尺寸切片后顺序持久化写入 Pebble KV 队尾。
func (q *pebbleLogSpillQueue) EnqueueBatch(rows []model.GatewayLogRow) error {
	if q == nil || q.kv == nil || len(rows) == 0 {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()

	for start := 0; start < len(rows); start += gwLogBatchMax {
		end := start + gwLogBatchMax
		if end > len(rows) {
			end = len(rows)
		}
		raw, err := json.Marshal(ensureGatewayLogChunkEventIDs(rows[start:end]))
		if err != nil {
			return err
		}
		if err := q.kv.PutCompressed(gwLogSpillNamespace, formatGatewayLogSpillKey(q.tail), raw); err != nil {
			return err
		}
		q.tail++
	}
	if err := q.saveMetaLocked(true); err != nil {
		q.syncPendingLocked()
		return err
	}
	q.syncPendingLocked()
	return nil
}

// EnqueueFront 将比当前队首更早的批次按原顺序插回队首（仅用于退出超时兜底保存局部在途批次）。
func (q *pebbleLogSpillQueue) EnqueueFront(rows []model.GatewayLogRow) error {
	if q == nil || q.kv == nil || len(rows) == 0 {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()

	// 计算需要的前插批次数，若低位空间不足则退化到队尾写入以绝不丢记录。
	chunks := (len(rows) + gwLogBatchMax - 1) / gwLogBatchMax
	if q.head < uint64(chunks) {
		for start := 0; start < len(rows); start += gwLogBatchMax {
			end := start + gwLogBatchMax
			if end > len(rows) {
				end = len(rows)
			}
			raw, err := json.Marshal(ensureGatewayLogChunkEventIDs(rows[start:end]))
			if err != nil {
				return err
			}
			if err := q.kv.PutCompressed(gwLogSpillNamespace, formatGatewayLogSpillKey(q.tail), raw); err != nil {
				return err
			}
			q.tail++
		}
		err := q.saveMetaLocked(true)
		q.syncPendingLocked()
		return err
	}

	// 从后向前插入切片，保持消费时严格 FIFO。
	for end := len(rows); end > 0; {
		start := end - gwLogBatchMax
		if start < 0 {
			start = 0
		}
		raw, err := json.Marshal(ensureGatewayLogChunkEventIDs(rows[start:end]))
		if err != nil {
			return err
		}
		q.head--
		if err := q.kv.PutCompressed(gwLogSpillNamespace, formatGatewayLogSpillKey(q.head), raw); err != nil {
			q.head++
			q.syncPendingLocked()
			return err
		}
		end = start
	}
	err := q.saveMetaLocked(true)
	q.syncPendingLocked()
	return err
}

// PeekOldest coalesces consecutive journal entries into a bounded DuckDB
// transaction. The returned sequence is the last key covered by the ACK.
func (q *pebbleLogSpillQueue) PeekOldest() (uint64, []model.GatewayLogRow, bool, error) {
	if q == nil || q.kv == nil {
		return 0, nil, false, nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()

	var batch []model.GatewayLogRow
	var last uint64
	for seq := q.head; seq < q.tail && len(batch) < gwLogBatchMax; seq++ {
		key := formatGatewayLogSpillKey(seq)
		raw, found, err := q.kv.GetCompressed(gwLogSpillNamespace, key)
		if err != nil {
			return 0, nil, false, err
		}
		if !found {
			if len(batch) == 0 {
				q.head++
				q.syncPendingLocked()
			}
			continue
		}
		var rows []model.GatewayLogRow
		if uerr := json.Unmarshal(raw, &rows); uerr != nil {
			return 0, nil, false, fmt.Errorf("invalid gateway journal entry %d: %w", seq, uerr)
		}
		if len(batch) > 0 && len(batch)+len(rows) > gwLogBatchMax {
			break
		}
		// Older journals may predate EventID. Persist the assigned IDs before
		// delivery, including if the process dies between COMMIT and ACK.
		changed := false
		for i := range rows {
			if rows[i].EventID == "" {
				ensureGatewayLogEventID(&rows[i])
				changed = true
			}
		}
		if changed {
			encoded, err := json.Marshal(rows)
			if err != nil {
				return 0, nil, false, err
			}
			if err := q.kv.PutCompressed(gwLogSpillNamespace, key, encoded); err != nil {
				return 0, nil, false, err
			}
			if err := q.saveMetaLocked(true); err != nil {
				return 0, nil, false, err
			}
		}
		last = seq
		batch = append(batch, rows...)
	}
	return last, batch, last >= q.head && q.head < q.tail, nil
}

// AckOldest 在对应批次成功落盘 DuckDB 后删除其 Pebble KV 键并推进 head 游标。
func (q *pebbleLogSpillQueue) AckOldest(seq uint64) error {
	if q == nil || q.kv == nil {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()

	if seq < q.head || seq >= q.tail {
		return fmt.Errorf("unexpected gateway journal ACK %d", seq)
	}
	for q.head <= seq {
		if err := q.kv.Delete(gwLogSpillNamespace, formatGatewayLogSpillKey(q.head)); err != nil {
			q.syncPendingLocked()
			return err
		}
		q.head++
	}
	q.syncPendingLocked()
	return q.saveMetaLocked(q.head == q.tail)
}

func (q *pebbleLogSpillQueue) HasPending() bool {
	if q == nil {
		return false
	}
	return q.pending.Load() > 0
}

func (q *pebbleLogSpillQueue) PendingBatches() uint64 {
	if q == nil {
		return 0
	}
	return q.pending.Load()
}
