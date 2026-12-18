package audit

import (
	"context"
	"sync"
	"time"

	"github.com/cloudreve/Cloudreve/v4/inventory"
	"github.com/cloudreve/Cloudreve/v4/inventory/types"
	"github.com/cloudreve/Cloudreve/v4/pkg/boolset"
	"github.com/cloudreve/Cloudreve/v4/pkg/logging"
	"github.com/cloudreve/Cloudreve/v4/pkg/setting"
)

const (
	defaultQueueSize   = 1024
	defaultBatchSize   = 50
	defaultFlushPeriod = 2 * time.Second
)

// Recorder asynchronously persists enabled audit log events without blocking callers.
type Recorder struct {
	client   inventory.AuditLogClient
	settings setting.Provider
	logger   logging.Logger

	ch     chan *inventory.AuditLogArgs
	close  chan struct{}
	wg     sync.WaitGroup
	mu     sync.RWMutex
	closed bool
}

// NewRecorder creates and starts a background audit log recorder.
func NewRecorder(client inventory.AuditLogClient, settings setting.Provider, logger logging.Logger) *Recorder {
	r := &Recorder{
		client:   client,
		settings: settings,
		logger:   logger,
		ch:       make(chan *inventory.AuditLogArgs, defaultQueueSize),
		close:    make(chan struct{}),
	}
	r.wg.Add(1)
	go r.run()
	return r
}

// Enabled checks whether the given event type is enabled in settings.
func (r *Recorder) Enabled(ctx context.Context, eventType types.AuditLogType) bool {
	if r == nil || r.settings == nil {
		return false
	}
	flags := r.settings.AuditEnabledFlags(ctx)
	if flags == "" {
		return false
	}
	bs, err := boolset.FromString(flags)
	if err != nil || bs == nil {
		return false
	}
	return bs.Enabled(int(eventType))
}

// Record enqueues an audit event if that event type is enabled.
func (r *Recorder) Record(ctx context.Context, args *inventory.AuditLogArgs) {
	if r == nil || args == nil {
		return
	}
	if !r.Enabled(ctx, args.Type) {
		return
	}
	if !r.settings.AuditRecordIP(ctx) {
		args.IP = ""
	}
	if args.CreatedAt.IsZero() {
		args.CreatedAt = time.Now()
	}

	r.mu.RLock()
	if r.closed {
		r.mu.RUnlock()
		return
	}
	select {
	case r.ch <- args:
	default:
		if r.logger != nil {
			r.logger.Warning("Audit log buffer is full, dropping event type %d", args.Type)
		}
	}
	r.mu.RUnlock()
}

// RecordNow writes an audit event synchronously (used for tests or critical shutdown events).
func (r *Recorder) RecordNow(ctx context.Context, args *inventory.AuditLogArgs) error {
	if r == nil || args == nil {
		return nil
	}
	if !r.Enabled(ctx, args.Type) {
		return nil
	}
	if !r.settings.AuditRecordIP(ctx) {
		args.IP = ""
	}
	if args.CreatedAt.IsZero() {
		args.CreatedAt = time.Now()
	}
	_, err := r.client.Create(ctx, args)
	return err
}

// Close flushes pending events and stops the background worker.
func (r *Recorder) Close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	close(r.close)
	r.mu.Unlock()
	r.wg.Wait()
}

func (r *Recorder) run() {
	defer r.wg.Done()
	ticker := time.NewTicker(defaultFlushPeriod)
	defer ticker.Stop()

	batch := make([]*inventory.AuditLogArgs, 0, defaultBatchSize)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := r.client.CreateBatch(ctx, batch)
		cancel()
		if err != nil && r.logger != nil {
			r.logger.Warning("Failed to flush %d audit log entries: %s", len(batch), err)
		}
		batch = batch[:0]
	}

	for {
		select {
		case item := <-r.ch:
			batch = append(batch, item)
			if len(batch) >= defaultBatchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		case <-r.close:
			for {
				select {
				case item := <-r.ch:
					batch = append(batch, item)
					if len(batch) >= defaultBatchSize {
						flush()
					}
				default:
					flush()
					return
				}
			}
		}
	}
}
