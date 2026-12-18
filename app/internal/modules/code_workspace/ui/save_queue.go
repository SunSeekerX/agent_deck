package ui

import (
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	codews "agent_deck/internal/modules/code_workspace"
)

var errWorkspaceSaveDiscarded = errors.New("workspace save queue is closed; pending save was discarded")

type codeWSFileSaveJob struct {
	key        string
	path       string
	name       string
	folders    []codews.WorkspaceFolder
	managedDir string
	onManaged  func([]codews.WorkspaceSummary)
	onComplete func(error)
	result     chan error
	seq        uint64
}

// codeWSSaveQueue serializes writes to .deck_ws.json files: auto-saves coalesce per file key while
// explicit SubmitWSFile/SaveWSFileSync calls preserve exact ordering and return their own result.
type codeWSSaveQueue struct {
	mu           sync.Mutex
	cond         *sync.Cond
	workerAlive  bool
	closed       bool
	nextSeq      uint64
	jobs         []*codeWSFileSaveJob
	pendingWS    map[string]*codeWSFileSaveJob
	activeKey    string
	activePath   string
	lastWSErr    map[string]error
	SaveWSFileFn func(wsFilePath, name string, folders []codews.WorkspaceFolder) error
}

func newCodeWSSaveQueue() *codeWSSaveQueue {
	q := &codeWSSaveQueue{}
	q.ensureInitLocked()
	return q
}

func (q *codeWSSaveQueue) ensureInitLocked() {
	if q.cond == nil {
		q.cond = sync.NewCond(&q.mu)
	}
	if q.pendingWS == nil {
		q.pendingWS = map[string]*codeWSFileSaveJob{}
	}
	if q.lastWSErr == nil {
		q.lastWSErr = map[string]error{}
	}
}

func wsQueueKey(p string) string { return codews.PathKey(filepath.Clean(strings.TrimSpace(p))) }

func (q *codeWSSaveQueue) enqueue(job *codeWSFileSaveJob) uint64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.ensureInitLocked()
	if q.closed {
		if job.result != nil {
			job.result <- errWorkspaceSaveDiscarded
		}
		return 0
	}
	q.nextSeq++
	job.seq = q.nextSeq
	if job.result != nil {
		// Explicit submissions must not be bypassed by subsequent auto-saves.
		delete(q.pendingWS, job.key)
		q.jobs = append(q.jobs, job)
	} else if pending := q.pendingWS[job.key]; pending != nil {
		*pending = *job
	} else {
		q.pendingWS[job.key] = job
		q.jobs = append(q.jobs, job)
	}
	if !q.workerAlive {
		q.workerAlive = true
		go q.workerLoop()
	}
	return job.seq
}

func (q *codeWSSaveQueue) EnqueueWSFile(path, name string, folders []codews.WorkspaceFolder, managedDir string, onManaged func([]codews.WorkspaceSummary), onComplete func(error)) uint64 {
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" || clean == "." {
		return 0
	}
	return q.enqueue(&codeWSFileSaveJob{
		key: wsQueueKey(clean), path: clean, name: name,
		folders:    append([]codews.WorkspaceFolder(nil), folders...),
		managedDir: managedDir, onManaged: onManaged, onComplete: onComplete,
	})
}

// SubmitWSFile reserves queue ordering synchronously on the caller goroutine and returns a 1-buffered result channel.
func (q *codeWSSaveQueue) SubmitWSFile(path, name string, folders []codews.WorkspaceFolder, managedDir string, onManaged func([]codews.WorkspaceSummary)) <-chan error {
	result := make(chan error, 1)
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" || clean == "." {
		result <- errors.New("workspace file path is empty")
		return result
	}
	q.enqueue(&codeWSFileSaveJob{
		key: wsQueueKey(clean), path: clean, name: name,
		folders:    append([]codews.WorkspaceFolder(nil), folders...),
		managedDir: managedDir, onManaged: onManaged, result: result,
	})
	return result
}

func (q *codeWSSaveQueue) SaveWSFileSync(path, name string, folders []codews.WorkspaceFolder, managedDir string, onManaged func([]codews.WorkspaceSummary)) error {
	return <-q.SubmitWSFile(path, name, folders, managedDir, onManaged)
}

func (q *codeWSSaveQueue) FlushAll(trackPath string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.ensureInitLocked()
	for q.workerAlive || len(q.jobs) > 0 {
		q.cond.Wait()
	}
	if strings.TrimSpace(trackPath) != "" {
		return q.lastWSErr[wsQueueKey(trackPath)]
	}
	keys := make([]string, 0, len(q.lastWSErr))
	for key, err := range q.lastWSErr {
		if err != nil {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	var errs []error
	for _, key := range keys {
		errs = append(errs, fmt.Errorf("%s: %w", key, q.lastWSErr[key]))
	}
	return errors.Join(errs...)
}

// WaitForTargets lets existing saves finish. Failed preflight must not discard pending edits.
func (q *codeWSSaveQueue) WaitForTargets(targets []deleteTargetEntry) error {
	if q == nil {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.ensureInitLocked()
	for q.workerAlive {
		pending := pathMatchesAnyDeleteTarget(q.activePath, targets)
		for _, job := range q.jobs {
			if job != nil && pathMatchesAnyDeleteTarget(job.path, targets) {
				pending = true
				break
			}
		}
		if !pending {
			break
		}
		q.cond.Wait()
	}
	for key, err := range q.lastWSErr {
		if err != nil && pathMatchesAnyDeleteTarget(filepath.FromSlash(key), targets) {
			return err
		}
	}
	return nil
}

func (q *codeWSSaveQueue) DiscardPending() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.ensureInitLocked()
	q.closed = true
	for _, job := range q.jobs {
		if job.result != nil {
			job.result <- errWorkspaceSaveDiscarded
		}
	}
	q.jobs = nil
	q.pendingWS = map[string]*codeWSFileSaveJob{}
	for q.workerAlive {
		q.cond.Wait()
	}
}

// Reopen re-enables the save queue after a cancelled quit sequence.
func (q *codeWSSaveQueue) Reopen() {
	q.mu.Lock()
	q.ensureInitLocked()
	q.closed = false
	q.mu.Unlock()
}

func (q *codeWSSaveQueue) HasPendingOrErr(path string) bool {
	key := wsQueueKey(path)
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.activeKey == key || q.lastWSErr[key] != nil {
		return true
	}
	for _, job := range q.jobs {
		if job.key == key {
			return true
		}
	}
	return false
}

func (q *codeWSSaveQueue) workerLoop() {
	for {
		q.mu.Lock()
		if len(q.jobs) == 0 {
			q.workerAlive = false
			q.cond.Broadcast()
			q.mu.Unlock()
			return
		}
		job := q.jobs[0]
		q.jobs[0] = nil
		q.jobs = q.jobs[1:]
		if q.pendingWS[job.key] == job {
			delete(q.pendingWS, job.key)
		}
		q.activeKey = job.key
		q.activePath = job.path
		saveFn := q.SaveWSFileFn
		q.mu.Unlock()

		if saveFn == nil {
			saveFn = codews.SaveWorkspaceFileAtomic
		}
		err := saveFn(job.path, job.name, job.folders)
		if err == nil && job.managedDir != "" && job.onManaged != nil {
			if list, lerr := codews.ListManagedWorkspaces(job.managedDir); lerr == nil {
				job.onManaged(list)
			}
		}
		if job.onComplete != nil {
			job.onComplete(err)
		}

		q.mu.Lock()
		q.lastWSErr[job.key] = err
		q.activeKey = ""
		q.activePath = ""
		if job.result != nil {
			job.result <- err
		}
		q.cond.Broadcast()
		q.mu.Unlock()
	}
}
