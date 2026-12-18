package audit

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/cloudreve/Cloudreve/v4/inventory"
)

type ArchiveStatus string

const (
	ArchiveStatusPending   ArchiveStatus = "pending"
	ArchiveStatusRunning   ArchiveStatus = "running"
	ArchiveStatusCompleted ArchiveStatus = "completed"
	ArchiveStatusFailed    ArchiveStatus = "failed"

	archiveTTL       = 15 * time.Minute
	archiveBatchSize = 500
)

var (
	ErrArchiveNotFound = errors.New("audit log archive job not found or expired")
	ErrArchiveNotReady = errors.New("audit log archive is not completed yet")
)

type ArchiveJob struct {
	ID         string
	NotBefore  time.Time
	NotAfter   time.Time
	Categories []int
	ExpiresAt  time.Time
	Status     ArchiveStatus
	MaxID      int
}

type ArchiveManifest struct {
	Format      string    `json:"format"`
	NotBefore   time.Time `json:"not_before"`
	NotAfter    time.Time `json:"not_after"`
	Categories  []int     `json:"categories,omitempty"`
	Count       int       `json:"count"`
	GeneratedAt time.Time `json:"generated_at"`
	DataFile    string    `json:"data_file"`
	SHA256      string    `json:"sha256"`
}

// ArchiveManager tracks short-lived in-memory archive export jobs.
type ArchiveManager struct {
	mu   sync.RWMutex
	jobs map[string]*ArchiveJob
}

func NewArchiveManager() *ArchiveManager {
	return &ArchiveManager{
		jobs: make(map[string]*ArchiveJob),
	}
}

func (m *ArchiveManager) cleanupLocked(now time.Time) {
	for id, j := range m.jobs {
		if now.After(j.ExpiresAt) {
			delete(m.jobs, id)
		}
	}
}

func (m *ArchiveManager) Create(notBefore, notAfter time.Time, categories []int) (*ArchiveJob, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return nil, err
	}
	id := hex.EncodeToString(buf)
	now := time.Now()
	job := &ArchiveJob{
		ID:         id,
		NotBefore:  notBefore,
		NotAfter:   notAfter,
		Categories: append([]int(nil), categories...),
		ExpiresAt:  now.Add(archiveTTL),
		Status:     ArchiveStatusPending,
	}

	m.mu.Lock()
	m.cleanupLocked(now)
	m.jobs[id] = job
	m.mu.Unlock()
	return job, nil
}

func (m *ArchiveManager) Get(id string) (*ArchiveJob, error) {
	m.mu.RLock()
	job, ok := m.jobs[id]
	m.mu.RUnlock()
	if !ok || time.Now().After(job.ExpiresAt) {
		return nil, ErrArchiveNotFound
	}
	copyJob := *job
	copyJob.Categories = append([]int(nil), job.Categories...)
	return &copyJob, nil
}

func (m *ArchiveManager) TryStart(id string) (*ArchiveJob, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	job, ok := m.jobs[id]
	if !ok || time.Now().After(job.ExpiresAt) {
		return nil, ErrArchiveNotFound
	}
	if job.Status != ArchiveStatusPending {
		return nil, ErrArchiveNotReady
	}
	job.Status = ArchiveStatusRunning
	copyJob := *job
	copyJob.Categories = append([]int(nil), job.Categories...)
	return &copyJob, nil
}

func (m *ArchiveManager) SetMaxID(id string, maxID int) {
	m.mu.Lock()
	if job, ok := m.jobs[id]; ok {
		job.MaxID = maxID
	}
	m.mu.Unlock()
}

func (m *ArchiveManager) SetStatus(id string, status ArchiveStatus) {
	m.mu.Lock()
	if job, ok := m.jobs[id]; ok {
		job.Status = status
		// Extend expiration slightly once completed so the user has time to confirm deletion.
		if status == ArchiveStatusCompleted {
			job.ExpiresAt = time.Now().Add(archiveTTL)
		}
	}
	m.mu.Unlock()
}

func (m *ArchiveManager) Delete(id string) {
	m.mu.Lock()
	delete(m.jobs, id)
	m.mu.Unlock()
}

// StreamZIP streams a ZIP archive containing events.jsonl and manifest.json to w.
func (m *ArchiveManager) StreamZIP(ctx context.Context, client inventory.AuditLogClient, id string, w io.Writer) error {
	job, err := m.TryStart(id)
	if err != nil {
		return err
	}
	return m.StreamZIPWithJob(ctx, client, job, w)
}

// StreamZIPWithJob streams a ZIP archive for a job already transitioned to running via TryStart.
func (m *ArchiveManager) StreamZIPWithJob(ctx context.Context, client inventory.AuditLogClient, job *ArchiveJob, w io.Writer) error {
	id := job.ID

	zw := zip.NewWriter(w)
	dataEntry, err := zw.Create("events.jsonl")
	if err != nil {
		m.SetStatus(id, ArchiveStatusFailed)
		return fmt.Errorf("create events.jsonl entry: %w", err)
	}

	hasher := sha256.New()
	mw := io.MultiWriter(dataEntry, hasher)

	count := 0
	afterID := 0
	for {
		batch, err := client.ListBatchForArchive(ctx, job.NotBefore, job.NotAfter, job.Categories, afterID, archiveBatchSize)
		if err != nil {
			m.SetStatus(id, ArchiveStatusFailed)
			_ = zw.Close()
			return fmt.Errorf("query audit logs for archive: %w", err)
		}
		if len(batch) == 0 {
			break
		}
		for _, entry := range batch {
			record := map[string]any{
				"id":             entry.ID,
				"created_at":     entry.CreatedAt,
				"type":           entry.Type,
				"correlation_id": entry.CorrelationID,
				"ip":             entry.IP,
				"user_id":        entry.UserID,
				"file_id":        entry.FileID,
				"entity_id":      entry.EntityID,
				"share_id":       entry.ShareID,
				"content":        entry.Content,
			}
			line, err := json.Marshal(record)
			if err != nil {
				m.SetStatus(id, ArchiveStatusFailed)
				_ = zw.Close()
				return fmt.Errorf("marshal audit log %d: %w", entry.ID, err)
			}
			if _, err := mw.Write(append(line, '\n')); err != nil {
				m.SetStatus(id, ArchiveStatusFailed)
				_ = zw.Close()
				return fmt.Errorf("write events.jsonl: %w", err)
			}
			count++
			afterID = entry.ID
		}
		if len(batch) < archiveBatchSize {
			break
		}
	}

	manifest := ArchiveManifest{
		Format:      "cloudreve-audit-archive-v1",
		NotBefore:   job.NotBefore,
		NotAfter:    job.NotAfter,
		Categories:  job.Categories,
		Count:       count,
		GeneratedAt: time.Now().UTC(),
		DataFile:    "events.jsonl",
		SHA256:      hex.EncodeToString(hasher.Sum(nil)),
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		m.SetStatus(id, ArchiveStatusFailed)
		_ = zw.Close()
		return err
	}
	manifestEntry, err := zw.Create("manifest.json")
	if err != nil {
		m.SetStatus(id, ArchiveStatusFailed)
		_ = zw.Close()
		return err
	}
	if _, err := manifestEntry.Write(manifestBytes); err != nil {
		m.SetStatus(id, ArchiveStatusFailed)
		_ = zw.Close()
		return err
	}
	if err := zw.Close(); err != nil {
		m.SetStatus(id, ArchiveStatusFailed)
		return err
	}

	m.SetMaxID(id, afterID)
	m.SetStatus(id, ArchiveStatusCompleted)
	return nil
}
