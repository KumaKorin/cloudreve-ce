package audit

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	stdsql "database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"path/filepath"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/cloudreve/Cloudreve/v4/ent"
	_ "github.com/cloudreve/Cloudreve/v4/ent/runtime"
	"github.com/cloudreve/Cloudreve/v4/inventory"
	"github.com/cloudreve/Cloudreve/v4/inventory/types"
	"github.com/cloudreve/Cloudreve/v4/pkg/boolset"
	"github.com/cloudreve/Cloudreve/v4/pkg/conf"
	"github.com/cloudreve/Cloudreve/v4/pkg/logging"
	"github.com/cloudreve/Cloudreve/v4/pkg/setting"
	"github.com/stretchr/testify/require"
)

type stubAuditSettings struct {
	setting.Provider
	flags    string
	recordIP bool
}

func (s *stubAuditSettings) AuditEnabledFlags(context.Context) string { return s.flags }
func (s *stubAuditSettings) AuditRecordIP(context.Context) bool       { return s.recordIP }

func newTestDB(t *testing.T) *ent.Client {
	t.Helper()
	db, err := stdsql.Open("sqlite3", filepath.Join(t.TempDir(), "audit.db")+"?_fk=1")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	client := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.SQLite, db)))
	require.NoError(t, client.Schema.Create(context.Background()))
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestRecorderAndArchive(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	logClient := inventory.NewAuditLogClient(db, conf.SQLiteDB)

	var bs boolset.BooleanSet
	boolset.Set(types.AuditLogUserLogin, true, &bs)
	boolset.Set(types.AuditLogReportAbuse, true, &bs)
	flags, err := bs.String()
	require.NoError(t, err)

	settings := &stubAuditSettings{flags: flags, recordIP: true}
	rec := NewRecorder(logClient, settings, logging.NewConsoleLogger(logging.LevelError))

	// Enabled event should be persisted with preserved UserAgent even when WithContent omits it.
	baseArgs := BuildArgs(ctx, types.AuditLogUserLogin, WithUserID(42), WithIP("1.2.3.4"), WithCorrelationID("cid-1"))
	baseArgs.Content.UserAgent = "TestUA/1.0"
	WithContent(&types.AuditLogContent{Reason: "ok"})(baseArgs)
	require.Equal(t, "TestUA/1.0", baseArgs.Content.UserAgent)
	rec.Record(ctx, baseArgs)
	// Disabled event should be skipped.
	rec.RecordEvent(ctx, types.AuditLogFileCreate, WithUserID(42), WithIP("1.2.3.4"))
	// IP recording off should strip IP.
	settings.recordIP = false
	rec.RecordEvent(ctx, types.AuditLogReportAbuse, WithShareID(7), WithIP("9.9.9.9"))
	rec.Close()

	res, err := logClient.List(ctx, &inventory.ListAuditLogArgs{
		PaginationArgs: &inventory.PaginationArgs{Page: 1, PageSize: 20, Order: inventory.OrderDirectionAsc},
	})
	require.NoError(t, err)
	require.Equal(t, 2, res.TotalItems)
	require.Equal(t, int(types.AuditLogUserLogin), res.Logs[0].Type)
	require.Equal(t, "1.2.3.4", res.Logs[0].IP)
	require.Equal(t, "cid-1", res.Logs[0].CorrelationID)
	require.Equal(t, int(types.AuditLogReportAbuse), res.Logs[1].Type)
	require.Equal(t, "", res.Logs[1].IP)

	// Test ZIP archive streaming + manifest SHA-256 verification.
	mgr := NewArchiveManager()
	job, err := mgr.Create(time.Now().Add(-time.Hour), time.Now().Add(time.Hour), nil)
	require.NoError(t, err)

	var buf bytes.Buffer
	require.NoError(t, mgr.StreamZIP(ctx, logClient, job.ID, &buf))
	// Second concurrent/replay download of the same token must be rejected.
	require.ErrorIs(t, mgr.StreamZIP(ctx, logClient, job.ID, io.Discard), ErrArchiveNotReady)
	got, err := mgr.Get(job.ID)
	require.NoError(t, err)
	require.Equal(t, ArchiveStatusCompleted, got.Status)
	require.Greater(t, got.MaxID, 0)

	// New event added after archive must NOT be deleted when deleting up to MaxID.
	afterEntry, err := logClient.Create(ctx, &inventory.AuditLogArgs{
		Type: types.AuditLogUserLogin,
	})
	require.NoError(t, err)
	maxID := got.MaxID
	deleted, err := logClient.DeleteBy(ctx, &inventory.DeleteAuditLogArgs{
		NotBefore: &got.NotBefore,
		NotAfter:  &got.NotAfter,
		MaxID:     &maxID,
	})
	require.NoError(t, err)
	require.Equal(t, 2, deleted)
	rem, err := logClient.List(ctx, &inventory.ListAuditLogArgs{
		PaginationArgs: &inventory.PaginationArgs{Page: 1, PageSize: 10},
	})
	require.NoError(t, err)
	require.Equal(t, 1, rem.TotalItems)
	require.Equal(t, afterEntry.ID, rem.Logs[0].ID)

	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	require.NoError(t, err)

	var dataBytes, manifestBytes []byte
	for _, f := range zr.File {
		rc, err := f.Open()
		require.NoError(t, err)
		b, err := io.ReadAll(rc)
		_ = rc.Close()
		require.NoError(t, err)
		switch f.Name {
		case "events.jsonl":
			dataBytes = b
		case "manifest.json":
			manifestBytes = b
		}
	}
	require.NotEmpty(t, dataBytes)
	require.NotEmpty(t, manifestBytes)

	var manifest ArchiveManifest
	require.NoError(t, json.Unmarshal(manifestBytes, &manifest))
	require.Equal(t, 2, manifest.Count)
	sum := sha256.Sum256(dataBytes)
	require.Equal(t, hex.EncodeToString(sum[:]), manifest.SHA256)

	// Test abuse report client CRUD + filtering.
	abuseClient := inventory.NewAbuseReportClient(db, conf.SQLiteDB)
	uid := 10
	sid := 20
	_, err = abuseClient.Create(ctx, &inventory.AbuseReportArgs{
		Category:       types.AbuseReportCategoryCopyright,
		Description:    "test report",
		ReportedUserID: &uid,
		ShareID:        &sid,
	})
	require.NoError(t, err)

	cat := types.AbuseReportCategoryCopyright
	arRes, err := abuseClient.List(ctx, &inventory.ListAbuseReportArgs{
		PaginationArgs: &inventory.PaginationArgs{Page: 1, PageSize: 10},
		Category:       &cat,
	})
	require.NoError(t, err)
	require.Equal(t, 1, arRes.TotalItems)
	require.Equal(t, "test report", arRes.Reports[0].Description)
	require.NoError(t, abuseClient.DeleteByIDs(ctx, arRes.Reports[0].ID))

	arRes2, err := abuseClient.List(ctx, &inventory.ListAbuseReportArgs{
		PaginationArgs: &inventory.PaginationArgs{Page: 1, PageSize: 10},
	})
	require.NoError(t, err)
	require.Equal(t, 0, arRes2.TotalItems)
}
