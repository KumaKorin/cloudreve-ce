package inventory

import (
	"context"

	"entgo.io/ent/dialect/sql"
	"github.com/cloudreve/Cloudreve/v4/ent"
	"github.com/cloudreve/Cloudreve/v4/ent/abusereport"
	"github.com/cloudreve/Cloudreve/v4/pkg/conf"
)

type (
	AbuseReportArgs struct {
		FileURI        string
		Category       int
		Description    string
		ShareID        *int
		ReportedUserID *int
		ReporterID     *int
	}

	ListAbuseReportArgs struct {
		*PaginationArgs
		ReporterID     *int
		ReportedUserID *int
		ShareID        *int
		Category       *int
		FileURI        string
	}

	ListAbuseReportResult struct {
		*PaginationResults
		Reports []*ent.AbuseReport
	}

	AbuseReportClient interface {
		TxOperator
		// Create inserts a new abuse report.
		Create(ctx context.Context, args *AbuseReportArgs) (*ent.AbuseReport, error)
		// List returns paginated abuse reports matching the given filters.
		List(ctx context.Context, args *ListAbuseReportArgs) (*ListAbuseReportResult, error)
		// DeleteByIDs deletes abuse reports by IDs.
		DeleteByIDs(ctx context.Context, ids ...int) error
	}
)

func NewAbuseReportClient(client *ent.Client, dbType conf.DBType) AbuseReportClient {
	return &abuseReportClient{client: client, maxSQlParam: sqlParamLimit(dbType)}
}

type abuseReportClient struct {
	client      *ent.Client
	maxSQlParam int
}

func (c *abuseReportClient) SetClient(newClient *ent.Client) TxOperator {
	return &abuseReportClient{client: newClient, maxSQlParam: c.maxSQlParam}
}

func (c *abuseReportClient) GetClient() *ent.Client {
	return c.client
}

func (c *abuseReportClient) Create(ctx context.Context, args *AbuseReportArgs) (*ent.AbuseReport, error) {
	stm := c.client.AbuseReport.Create().
		SetFileURI(args.FileURI).
		SetCategory(args.Category).
		SetDescription(args.Description)
	if args.ShareID != nil && *args.ShareID > 0 {
		stm.SetShareID(*args.ShareID)
	}
	if args.ReportedUserID != nil && *args.ReportedUserID > 0 {
		stm.SetReportedUserID(*args.ReportedUserID)
	}
	if args.ReporterID != nil && *args.ReporterID > 0 {
		stm.SetReporterID(*args.ReporterID)
	}
	return stm.Save(ctx)
}

func (c *abuseReportClient) List(ctx context.Context, args *ListAbuseReportArgs) (*ListAbuseReportResult, error) {
	query := c.client.AbuseReport.Query()

	if args.ReporterID != nil && *args.ReporterID > 0 {
		query.Where(abusereport.ReporterID(*args.ReporterID))
	}
	if args.ReportedUserID != nil && *args.ReportedUserID > 0 {
		query.Where(abusereport.ReportedUserID(*args.ReportedUserID))
	}
	if args.ShareID != nil && *args.ShareID > 0 {
		query.Where(abusereport.ShareID(*args.ShareID))
	}
	if args.Category != nil && *args.Category >= 0 {
		query.Where(abusereport.Category(*args.Category))
	}
	if args.FileURI != "" {
		query.Where(abusereport.FileURIContains(args.FileURI))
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
	case abusereport.FieldID:
		query.Order(abusereport.ByID(orderDir))
	case abusereport.FieldCategory:
		query.Order(abusereport.ByCategory(orderDir), abusereport.ByID(sql.OrderDesc()))
	default:
		query.Order(abusereport.ByCreatedAt(orderDir), abusereport.ByID(orderDir))
	}

	reports, err := query.
		Limit(pageSize).
		Offset((page - 1) * pageSize).
		All(ctx)
	if err != nil {
		return nil, err
	}

	return &ListAbuseReportResult{
		PaginationResults: &PaginationResults{
			Page:       page,
			PageSize:   pageSize,
			TotalItems: total,
		},
		Reports: reports,
	}, nil
}

func (c *abuseReportClient) DeleteByIDs(ctx context.Context, ids ...int) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := c.client.AbuseReport.Delete().Where(abusereport.IDIn(ids...)).Exec(ctx)
	return err
}
