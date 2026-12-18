package admin

import (
	"strconv"
	"strings"
	"time"

	"github.com/cloudreve/Cloudreve/v4/application/dependency"
	"github.com/cloudreve/Cloudreve/v4/ent"
	"github.com/cloudreve/Cloudreve/v4/ent/schema"
	"github.com/cloudreve/Cloudreve/v4/ent/share"
	"github.com/cloudreve/Cloudreve/v4/ent/user"
	"github.com/cloudreve/Cloudreve/v4/inventory"
	"github.com/cloudreve/Cloudreve/v4/pkg/hashid"
	"github.com/cloudreve/Cloudreve/v4/pkg/serializer"
	"github.com/gin-gonic/gin"
)

type (
	AbuseReportEdges struct {
		ReportedUser *ent.User  `json:"reported_user,omitempty"`
		Reporter     *ent.User  `json:"reporter,omitempty"`
		Share        *ent.Share `json:"share,omitempty"`
	}

	AbuseReportResponse struct {
		ID             int              `json:"id"`
		CreatedAt      time.Time        `json:"created_at"`
		UpdatedAt      time.Time        `json:"updated_at"`
		FileURI        string           `json:"file_uri,omitempty"`
		Category       int              `json:"category"`
		Description    string           `json:"description,omitempty"`
		ShareID        *int             `json:"share_id,omitempty"`
		ReportedUserID *int             `json:"reported_user_id,omitempty"`
		ReporterID     *int             `json:"reporter_id,omitempty"`
		Edges          AbuseReportEdges `json:"edges"`
		UserHashID     string           `json:"user_hash_id,omitempty"`
		ReporterHashID string           `json:"reporter_hash_id,omitempty"`
		ShareHashID    string           `json:"share_hash_id,omitempty"`
	}

	ListAbuseReportResponse struct {
		Reports    []AbuseReportResponse        `json:"reports"`
		Pagination *inventory.PaginationResults `json:"pagination"`
	}

	BatchDeleteAbuseReportService struct {
		IDs []int `json:"ids" binding:"required,min=1"`
	}
	BatchDeleteAbuseReportParamCtx struct{}
)

func (s *AdminListService) AbuseReports(c *gin.Context) (*ListAbuseReportResponse, error) {
	dep := dependency.FromContext(c)
	args := &inventory.ListAbuseReportArgs{
		PaginationArgs: &inventory.PaginationArgs{
			Page:     s.Page,
			PageSize: s.PageSize,
			OrderBy:  s.OrderBy,
			Order:    inventory.OrderDirection(s.OrderDirection),
		},
	}

	if v := strings.TrimSpace(s.Conditions["reporter_id"]); v != "" {
		id, err := parseIDOrHash(dep.HashIDEncoder(), v, hashid.UserID)
		if err != nil {
			return nil, serializer.NewError(serializer.CodeParamErr, "Invalid reporter ID", err)
		}
		args.ReporterID = &id
	}
	if v := strings.TrimSpace(s.Conditions["reported_user_id"]); v != "" {
		id, err := parseIDOrHash(dep.HashIDEncoder(), v, hashid.UserID)
		if err != nil {
			return nil, serializer.NewError(serializer.CodeParamErr, "Invalid reported user ID", err)
		}
		args.ReportedUserID = &id
	}
	if v := strings.TrimSpace(s.Conditions["share_id"]); v != "" {
		id, err := parseIDOrHash(dep.HashIDEncoder(), v, hashid.ShareID)
		if err != nil {
			return nil, serializer.NewError(serializer.CodeParamErr, "Invalid share ID", err)
		}
		args.ShareID = &id
	}
	if v := strings.TrimSpace(s.Conditions["category"]); v != "" {
		cat, err := strconv.Atoi(v)
		if err != nil {
			return nil, serializer.NewError(serializer.CodeParamErr, "Invalid category", err)
		}
		args.Category = &cat
	}
	if v := strings.TrimSpace(s.Conditions["file_uri"]); v != "" {
		args.FileURI = v
	}

	res, err := dep.AbuseReportClient().List(c, args)
	if err != nil {
		return nil, serializer.NewError(serializer.CodeDBError, "Failed to list abuse reports", err)
	}

	return &ListAbuseReportResponse{
		Reports:    hydrateAbuseReports(c, dep, res.Reports),
		Pagination: res.PaginationResults,
	}, nil
}

func (s *BatchDeleteAbuseReportService) DeleteAbuseReports(c *gin.Context) error {
	dep := dependency.FromContext(c)
	if err := dep.AbuseReportClient().DeleteByIDs(c, s.IDs...); err != nil {
		return serializer.NewError(serializer.CodeDBError, "Failed to delete abuse reports", err)
	}
	return nil
}

func hydrateAbuseReports(c *gin.Context, dep dependency.Dep, reports []*ent.AbuseReport) []AbuseReportResponse {
	if len(reports) == 0 {
		return []AbuseReportResponse{}
	}
	db := dep.DBClient()
	hasher := dep.HashIDEncoder()

	userIDSet := make(map[int]struct{})
	shareIDSet := make(map[int]struct{})

	for _, r := range reports {
		if r.ReportedUserID != nil && *r.ReportedUserID > 0 {
			userIDSet[*r.ReportedUserID] = struct{}{}
		}
		if r.ReporterID != nil && *r.ReporterID > 0 {
			userIDSet[*r.ReporterID] = struct{}{}
		}
		if r.ShareID != nil && *r.ShareID > 0 {
			shareIDSet[*r.ShareID] = struct{}{}
		}
	}

	queryCtx := schema.SkipSoftDelete(c)

	usersMap := make(map[int]*ent.User)
	if ids := mapKeys(userIDSet); len(ids) > 0 {
		if rows, err := db.User.Query().Where(user.IDIn(ids...)).All(queryCtx); err == nil {
			for _, row := range rows {
				usersMap[row.ID] = row
			}
		}
	}

	sharesMap := make(map[int]*ent.Share)
	if ids := mapKeys(shareIDSet); len(ids) > 0 {
		if rows, err := db.Share.Query().Where(share.IDIn(ids...)).All(queryCtx); err == nil {
			for _, row := range rows {
				sharesMap[row.ID] = row
			}
		}
	}

	out := make([]AbuseReportResponse, 0, len(reports))
	for _, r := range reports {
		item := AbuseReportResponse{
			ID:             r.ID,
			CreatedAt:      r.CreatedAt,
			UpdatedAt:      r.UpdatedAt,
			FileURI:        r.FileURI,
			Category:       r.Category,
			Description:    r.Description,
			ShareID:        r.ShareID,
			ReportedUserID: r.ReportedUserID,
			ReporterID:     r.ReporterID,
		}
		if r.ReportedUserID != nil && *r.ReportedUserID > 0 {
			item.UserHashID = hashid.EncodeUserID(hasher, *r.ReportedUserID)
			if u, ok := usersMap[*r.ReportedUserID]; ok {
				item.Edges.ReportedUser = u
			}
		}
		if r.ReporterID != nil && *r.ReporterID > 0 {
			item.ReporterHashID = hashid.EncodeUserID(hasher, *r.ReporterID)
			if u, ok := usersMap[*r.ReporterID]; ok {
				item.Edges.Reporter = u
			}
		}
		if r.ShareID != nil && *r.ShareID > 0 {
			item.ShareHashID = hashid.EncodeShareID(hasher, *r.ShareID)
			if sh, ok := sharesMap[*r.ShareID]; ok {
				item.Edges.Share = sh
			}
		}
		out = append(out, item)
	}
	return out
}
