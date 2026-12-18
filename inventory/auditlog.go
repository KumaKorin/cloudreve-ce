package inventory

import (
	"context"
	"time"

	"entgo.io/ent/dialect/sql"
	"github.com/cloudreve/Cloudreve/v4/ent"
	"github.com/cloudreve/Cloudreve/v4/ent/auditlog"
	"github.com/cloudreve/Cloudreve/v4/inventory/types"
	"github.com/cloudreve/Cloudreve/v4/pkg/conf"
)

type (
	AuditLogArgs struct {
		Type          types.AuditLogType
		CorrelationID string
		IP            string
		Content       *types.AuditLogContent
		UserID        *int
		FileID        *int
		EntityID      *int
		ShareID       *int
		CreatedAt     time.Time
	}

	ListAuditLogArgs struct {
		*PaginationArgs
		UserID        *int
		IP            string
		Types         []int
		CorrelationID string
		FileID        *int
	}

	ListAuditLogResult struct {
		*PaginationResults
		Logs []*ent.AuditLog
	}

	DeleteAuditLogArgs struct {
		NotBefore  *time.Time
		NotAfter   *time.Time
		MaxID      *int
		Categories []int
	}

	AuditLogClient interface {
		TxOperator
		// Create inserts a single audit log entry.
		Create(ctx context.Context, args *AuditLogArgs) (*ent.AuditLog, error)
		// CreateBatch inserts multiple audit log entries in a single batch.
		CreateBatch(ctx context.Context, args []*AuditLogArgs) error
		// GetByID returns a single audit log entry by ID.
		GetByID(ctx context.Context, id int) (*ent.AuditLog, error)
		// List returns paginated audit log entries matching the given filters.
		List(ctx context.Context, args *ListAuditLogArgs) (*ListAuditLogResult, error)
		// DeleteByIDs deletes audit log entries by IDs.
		DeleteByIDs(ctx context.Context, ids ...int) error
		// DeleteBy deletes audit log entries matching time range and categories.
		DeleteBy(ctx context.Context, args *DeleteAuditLogArgs) (int, error)
		// ListBatchForArchive returns up to limit audit logs strictly after afterID matching the range and categories.
		ListBatchForArchive(ctx context.Context, notBefore, notAfter time.Time, categories []int, afterID int, limit int) ([]*ent.AuditLog, error)
		// ListByFile returns cursor-paginated audit logs for a specific file ID.
		ListByFile(ctx context.Context, fileID int, types []int, userID *int, beforeID int, limit int) ([]*ent.AuditLog, error)
	}
)

func NewAuditLogClient(client *ent.Client, dbType conf.DBType) AuditLogClient {
	return &auditLogClient{client: client, maxSQlParam: sqlParamLimit(dbType)}
}

type auditLogClient struct {
	client      *ent.Client
	maxSQlParam int
}

func (c *auditLogClient) SetClient(newClient *ent.Client) TxOperator {
	return &auditLogClient{client: newClient, maxSQlParam: c.maxSQlParam}
}

func (c *auditLogClient) GetClient() *ent.Client {
	return c.client
}

func (c *auditLogClient) buildCreate(args *AuditLogArgs) *ent.AuditLogCreate {
	stm := c.client.AuditLog.Create().
		SetType(int(args.Type)).
		SetCorrelationID(args.CorrelationID).
		SetIP(args.IP)
	if args.Content != nil {
		stm.SetContent(args.Content)
	}
	if args.UserID != nil && *args.UserID > 0 {
		stm.SetUserID(*args.UserID)
	}
	if args.FileID != nil && *args.FileID > 0 {
		stm.SetFileID(*args.FileID)
	}
	if args.EntityID != nil && *args.EntityID > 0 {
		stm.SetEntityID(*args.EntityID)
	}
	if args.ShareID != nil && *args.ShareID > 0 {
		stm.SetShareID(*args.ShareID)
	}
	if !args.CreatedAt.IsZero() {
		stm.SetCreatedAt(args.CreatedAt)
	}
	return stm
}

func (c *auditLogClient) Create(ctx context.Context, args *AuditLogArgs) (*ent.AuditLog, error) {
	return c.buildCreate(args).Save(ctx)
}

func (c *auditLogClient) CreateBatch(ctx context.Context, args []*AuditLogArgs) error {
	if len(args) == 0 {
		return nil
	}
	builders := make([]*ent.AuditLogCreate, 0, len(args))
	for _, a := range args {
		builders = append(builders, c.buildCreate(a))
	}
	return c.client.AuditLog.CreateBulk(builders...).Exec(ctx)
}

func (c *auditLogClient) GetByID(ctx context.Context, id int) (*ent.AuditLog, error) {
	return c.client.AuditLog.Query().Where(auditlog.ID(id)).First(ctx)
}

func (c *auditLogClient) List(ctx context.Context, args *ListAuditLogArgs) (*ListAuditLogResult, error) {
	query := c.client.AuditLog.Query()

	if args.UserID != nil && *args.UserID > 0 {
		query.Where(auditlog.UserID(*args.UserID))
	}
	if args.IP != "" {
		query.Where(auditlog.IPContains(args.IP))
	}
	if len(args.Types) > 0 {
		query.Where(auditlog.TypeIn(args.Types...))
	}
	if args.CorrelationID != "" {
		query.Where(auditlog.CorrelationID(args.CorrelationID))
	}
	if args.FileID != nil && *args.FileID > 0 {
		query.Where(auditlog.FileID(*args.FileID))
	}

	total, err := query.Clone().Count(ctx)
	if err != nil {
		return nil, err
	}

	page := args.Page
	if page < 1 {
		page = 1
	}
	pageSize := capPageSize(c.maxSQlParam, args.PageSize, 10)
	if pageSize <= 0 {
		pageSize = 20
	}

	orderDir := getOrderTerm(args.Order)
	switch args.OrderBy {
	case auditlog.FieldID:
		query.Order(auditlog.ByID(orderDir))
	case auditlog.FieldType:
		query.Order(auditlog.ByType(orderDir), auditlog.ByID(sql.OrderDesc()))
	default:
		query.Order(auditlog.ByCreatedAt(orderDir), auditlog.ByID(orderDir))
	}

	logs, err := query.
		Limit(pageSize).
		Offset((page - 1) * pageSize).
		All(ctx)
	if err != nil {
		return nil, err
	}

	return &ListAuditLogResult{
		PaginationResults: &PaginationResults{
			Page:       page,
			PageSize:   pageSize,
			TotalItems: total,
		},
		Logs: logs,
	}, nil
}

func (c *auditLogClient) DeleteByIDs(ctx context.Context, ids ...int) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := c.client.AuditLog.Delete().Where(auditlog.IDIn(ids...)).Exec(ctx)
	return err
}

func (c *auditLogClient) DeleteBy(ctx context.Context, args *DeleteAuditLogArgs) (int, error) {
	q := c.client.AuditLog.Delete()
	if args.NotBefore != nil && !args.NotBefore.IsZero() {
		q.Where(auditlog.CreatedAtGTE(*args.NotBefore))
	}
	if args.NotAfter != nil && !args.NotAfter.IsZero() {
		q.Where(auditlog.CreatedAtLTE(*args.NotAfter))
	}
	if args.MaxID != nil {
		q.Where(auditlog.IDLTE(*args.MaxID))
	}
	if len(args.Categories) > 0 {
		q.Where(auditlog.TypeIn(args.Categories...))
	}
	return q.Exec(ctx)
}

func (c *auditLogClient) ListBatchForArchive(ctx context.Context, notBefore, notAfter time.Time, categories []int, afterID int, limit int) ([]*ent.AuditLog, error) {
	q := c.client.AuditLog.Query().
		Where(
			auditlog.CreatedAtGTE(notBefore),
			auditlog.CreatedAtLTE(notAfter),
			auditlog.IDGT(afterID),
		)
	if len(categories) > 0 {
		q.Where(auditlog.TypeIn(categories...))
	}
	return q.Order(auditlog.ByID(sql.OrderAsc())).Limit(limit).All(ctx)
}

func (c *auditLogClient) ListByFile(ctx context.Context, fileID int, types []int, userID *int, beforeID int, limit int) ([]*ent.AuditLog, error) {
	q := c.client.AuditLog.Query().
		Where(auditlog.FileID(fileID))
	if len(types) > 0 {
		q.Where(auditlog.TypeIn(types...))
	}
	if userID != nil && *userID > 0 {
		q.Where(auditlog.UserID(*userID))
	}
	if beforeID > 0 {
		q.Where(auditlog.IDLT(beforeID))
	}
	return q.Order(auditlog.ByID(sql.OrderDesc())).Limit(limit).All(ctx)
}
