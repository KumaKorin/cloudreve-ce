package manager

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/cloudreve/Cloudreve/v4/application/dependency"
	"github.com/cloudreve/Cloudreve/v4/ent"
	"github.com/cloudreve/Cloudreve/v4/ent/task"
	"github.com/cloudreve/Cloudreve/v4/inventory"
	"github.com/cloudreve/Cloudreve/v4/inventory/types"
	"github.com/cloudreve/Cloudreve/v4/pkg/filemanager/fs"
	"github.com/cloudreve/Cloudreve/v4/pkg/logging"
	"github.com/cloudreve/Cloudreve/v4/pkg/queue"
	"github.com/cloudreve/Cloudreve/v4/pkg/setting"
)

const (
	emptyFileSHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	emptyFileSHA1   = "da39a3ee5e6b4b0d3255bfef95601890afd80709"
	sha256BufSize   = 32 * 1024
)

var (
	inFlightSHA256 sync.Map // map[int]struct{}

	backfillMu     sync.RWMutex
	backfillStates = make(map[int]*sha256BackfillEntry)
)

type (
	// SHA256Task is an in-memory queue task (never persisted to DB tasks table)
	// that stream-computes SHA-256 and SHA-1 for a non-encrypted version entity.
	SHA256Task struct {
		*queue.InMemoryTask
		entityID  int
		cancelCtx context.Context
		onDone    func(skipped bool, err error)
		doneOnce  sync.Once
	}

	SHA256BackfillStatus struct {
		PolicyID   int        `json:"policy_id"`
		Status     string     `json:"status"` // idle, running, completed, cancelled, error
		Total      int        `json:"total"`
		Processed  int        `json:"processed"`
		Skipped    int        `json:"skipped"`
		Failed     int        `json:"failed"`
		LastError  string     `json:"last_error,omitempty"`
		StartedAt  *time.Time `json:"started_at,omitempty"`
		FinishedAt *time.Time `json:"finished_at,omitempty"`
	}

	sha256BackfillEntry struct {
		mu     sync.Mutex
		status SHA256BackfillStatus
		cancel context.CancelFunc
	}
)

// NewSHA256Task creates a new in-memory SHA-256/SHA-1 extraction task.
func NewSHA256Task(ctx context.Context, entityID int, cancelCtx context.Context, onDone func(skipped bool, err error)) *SHA256Task {
	return &SHA256Task{
		InMemoryTask: &queue.InMemoryTask{
			DBTask: &queue.DBTask{
				Task: &ent.Task{
					Type:          "sha256_extract",
					CorrelationID: logging.CorrelationID(ctx),
					PublicState:   &types.TaskPublicState{},
				},
			},
		},
		entityID:  entityID,
		cancelCtx: cancelCtx,
		onDone:    onDone,
	}
}

func (t *SHA256Task) notifyDone(skipped bool, err error) {
	if t.onDone != nil {
		t.doneOnce.Do(func() {
			t.onDone(skipped, err)
		})
	}
}

func (t *SHA256Task) OnError(err error, d time.Duration) {
	t.InMemoryTask.OnError(err, d)
	t.notifyDone(false, err)
}

func (t *SHA256Task) Do(ctx context.Context) (task.Status, error) {
	runCtx := ctx
	var cancel context.CancelFunc
	if t.cancelCtx != nil {
		select {
		case <-t.cancelCtx.Done():
			t.notifyDone(false, t.cancelCtx.Err())
			return task.StatusCompleted, nil
		default:
		}
		runCtx, cancel = context.WithCancel(ctx)
		defer cancel()
		go func() {
			select {
			case <-t.cancelCtx.Done():
				cancel()
			case <-runCtx.Done():
			}
		}()
	}

	if _, loaded := inFlightSHA256.LoadOrStore(t.entityID, struct{}{}); loaded {
		t.notifyDone(true, nil)
		return task.StatusCompleted, nil
	}
	defer inFlightSHA256.Delete(t.entityID)

	dep := dependency.FromContext(ctx)
	if dep == nil {
		err := errors.New("dependency missing in context")
		t.notifyDone(false, err)
		return task.StatusError, fmt.Errorf("%s (%w)", err, queue.CriticalErr)
	}

	skipped, err := computeAndSaveEntityHashes(runCtx, dep, t.entityID)
	if err != nil {
		if t.cancelCtx != nil && t.cancelCtx.Err() != nil {
			t.notifyDone(false, t.cancelCtx.Err())
			return task.StatusCompleted, nil
		}
		return task.StatusError, err
	}

	t.notifyDone(skipped, nil)
	return task.StatusCompleted, nil
}

func computeAndSaveEntityHashes(ctx context.Context, dep dependency.Dep, entityID int) (bool, error) {
	loadCtx := context.WithValue(ctx, inventory.LoadEntityStoragePolicy{}, true)
	entEntity, err := dep.FileClient().GetEntityByID(loadCtx, entityID)
	if err != nil {
		if ent.IsNotFound(err) {
			return true, nil
		}
		return false, fmt.Errorf("failed to load entity %d: %w", entityID, err)
	}

	if entEntity.Type != int(types.EntityTypeVersion) || entEntity.ReferenceCount <= 0 {
		return true, nil
	}
	if entEntity.Props != nil {
		if entEntity.Props.EncryptMetadata != nil {
			return true, nil
		}
		if entEntity.Props.SHA256 != "" && entEntity.Props.SHA1 != "" {
			return true, nil
		}
	}

	var sha256Hex, sha1Hex string
	if entEntity.Size == 0 {
		sha256Hex = emptyFileSHA256
		sha1Hex = emptyFileSHA1
	} else {
		fm := NewFileManager(dep, nil).(*manager)
		opts := []fs.Option{fs.WithEntity(fs.NewEntity(entEntity))}
		policy := entEntity.Edges.StoragePolicy
		if policy == nil && entEntity.StoragePolicyEntities > 0 {
			policy, err = dep.StoragePolicyClient().GetPolicyByID(ctx, entEntity.StoragePolicyEntities)
			if err != nil {
				return false, fmt.Errorf("failed to load storage policy %d for entity %d: %w", entEntity.StoragePolicyEntities, entityID, err)
			}
		}
		if policy != nil {
			opts = append(opts, fs.WithPolicy(policy))
		}
		es, err := fm.GetEntitySource(ctx, entEntity.ID, opts...)
		if err != nil {
			return false, fmt.Errorf("failed to get entity source for %d: %w", entityID, err)
		}
		defer es.Close()

		h256 := sha256.New()
		h1 := sha1.New()
		buf := make([]byte, sha256BufSize)
		if _, err := io.CopyBuffer(io.MultiWriter(h256, h1), es, buf); err != nil {
			return false, fmt.Errorf("failed to stream hash entity %d: %w", entityID, err)
		}

		sha256Hex = hex.EncodeToString(h256.Sum(nil))
		sha1Hex = hex.EncodeToString(h1.Sum(nil))
	}

	if err := dep.FileClient().UpdateEntityProps(ctx, entityID, func(p *types.EntityProps) {
		p.SHA256 = sha256Hex
		p.SHA1 = sha1Hex
	}); err != nil {
		return false, fmt.Errorf("failed to save hashes for entity %d: %w", entityID, err)
	}

	return false, nil
}

// sha256ForNewEntity queues an in-memory SHA-256/SHA-1 extraction task after a new entity is uploaded.
func (m *manager) sha256ForNewEntity(ctx context.Context, session *fs.UploadSession) {
	if session == nil || session.Policy == nil || !session.Policy.Settings.SaveSHA256 {
		return
	}
	if session.EncryptMetadata != nil || session.EntityID <= 0 {
		return
	}
	if session.Props != nil && session.Props.EntityType != nil && *session.Props.EntityType != types.EntityTypeVersion {
		return
	}

	t := NewSHA256Task(ctx, session.EntityID, nil, nil)
	if err := m.dep.SHA256Queue(ctx).QueueTask(ctx, t); err != nil {
		m.l.Warning("Failed to queue SHA-256 extraction task for entity %d: %s", session.EntityID, err)
	}
}

// GetSHA256BackfillStatus returns the current in-memory backfill status for a storage policy.
func GetSHA256BackfillStatus(policyID int) SHA256BackfillStatus {
	backfillMu.RLock()
	entry, ok := backfillStates[policyID]
	backfillMu.RUnlock()
	if !ok {
		return SHA256BackfillStatus{
			PolicyID: policyID,
			Status:   "idle",
		}
	}

	entry.mu.Lock()
	defer entry.mu.Unlock()
	return entry.status
}

// CancelSHA256Backfill cancels a running backfill for a storage policy.
func CancelSHA256Backfill(policyID int) SHA256BackfillStatus {
	backfillMu.RLock()
	entry, ok := backfillStates[policyID]
	backfillMu.RUnlock()
	if !ok {
		return SHA256BackfillStatus{
			PolicyID: policyID,
			Status:   "idle",
		}
	}

	entry.mu.Lock()
	if entry.cancel != nil && entry.status.Status == "running" {
		entry.cancel()
	}
	st := entry.status
	entry.mu.Unlock()
	return st
}

// StartSHA256Backfill starts an in-memory backfill coordinator for all non-encrypted version entities
// in the given storage policy that do not yet have SHA-256 / SHA-1 hashes.
func StartSHA256Backfill(dep dependency.Dep, policyID int) (SHA256BackfillStatus, error) {
	backfillMu.Lock()
	if existing, ok := backfillStates[policyID]; ok {
		existing.mu.Lock()
		if existing.status.Status == "running" {
			st := existing.status
			existing.mu.Unlock()
			backfillMu.Unlock()
			return st, nil
		}
		existing.mu.Unlock()
	}

	now := time.Now()
	bgCtx, cancel := context.WithCancel(context.Background())
	entry := &sha256BackfillEntry{
		status: SHA256BackfillStatus{
			PolicyID:  policyID,
			Status:    "running",
			StartedAt: &now,
		},
		cancel: cancel,
	}
	backfillStates[policyID] = entry
	backfillMu.Unlock()

	go runSHA256Backfill(bgCtx, dep, policyID, entry)

	entry.mu.Lock()
	st := entry.status
	entry.mu.Unlock()
	return st, nil
}

func runSHA256Backfill(ctx context.Context, dep dependency.Dep, policyID int, entry *sha256BackfillEntry) {
	logger := dep.Logger()
	fileClient := dep.FileClient()

	total, err := fileClient.CountVersionEntitiesByPolicy(ctx, policyID)
	if err != nil {
		now := time.Now()
		entry.mu.Lock()
		entry.status.Status = "error"
		entry.status.LastError = err.Error()
		entry.status.FinishedAt = &now
		entry.mu.Unlock()
		return
	}

	entry.mu.Lock()
	entry.status.Total = total
	entry.mu.Unlock()

	qSetting := dep.SettingProvider().Queue(ctx, setting.QueueTypeSHA256)
	maxInFlight := qSetting.WorkerNum * 2
	if maxInFlight < 2 {
		maxInFlight = 2
	}
	sem := make(chan struct{}, maxInFlight)
	var wg sync.WaitGroup

	afterID := 0
	const pageSize = 100
	for {
		if ctx.Err() != nil {
			break
		}

		entities, err := fileClient.ListVersionEntitiesByPolicyCursor(ctx, policyID, afterID, pageSize)
		if err != nil {
			entry.mu.Lock()
			entry.status.LastError = err.Error()
			entry.mu.Unlock()
			logger.Warning("SHA-256 backfill cursor query failed for policy %d: %s", policyID, err)
			break
		}
		if len(entities) == 0 {
			break
		}

		for _, e := range entities {
			afterID = e.ID
			if ctx.Err() != nil {
				break
			}

			// Fast-skip encrypted or already-hashed entities without touching the queue.
			if e.ReferenceCount <= 0 ||
				(e.Props != nil && (e.Props.EncryptMetadata != nil || (e.Props.SHA256 != "" && e.Props.SHA1 != ""))) {
				entry.mu.Lock()
				entry.status.Skipped++
				entry.mu.Unlock()
				continue
			}

			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				break
			}
			if ctx.Err() != nil {
				break
			}

			wg.Add(1)
			entityID := e.ID
			t := NewSHA256Task(ctx, entityID, ctx, func(skipped bool, taskErr error) {
				defer func() {
					<-sem
					wg.Done()
				}()
				entry.mu.Lock()
				defer entry.mu.Unlock()
				if taskErr != nil {
					if !errors.Is(taskErr, context.Canceled) {
						entry.status.Failed++
						entry.status.LastError = taskErr.Error()
					}
					return
				}
				if skipped {
					entry.status.Skipped++
				} else {
					entry.status.Processed++
				}
			})

			if err := dep.SHA256Queue(ctx).QueueTask(ctx, t); err != nil {
				<-sem
				wg.Done()
				entry.mu.Lock()
				entry.status.Failed++
				entry.status.LastError = err.Error()
				entry.mu.Unlock()
				logger.Warning("SHA-256 backfill failed to queue entity %d: %s", entityID, err)
			}
		}
	}

	wg.Wait()

	now := time.Now()
	entry.mu.Lock()
	if ctx.Err() != nil {
		entry.status.Status = "cancelled"
	} else {
		entry.status.Status = "completed"
	}
	entry.status.FinishedAt = &now
	entry.mu.Unlock()
}
