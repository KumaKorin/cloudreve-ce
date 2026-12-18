package admin

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cloudreve/Cloudreve/v4/application/dependency"
	"github.com/cloudreve/Cloudreve/v4/ent"
	"github.com/cloudreve/Cloudreve/v4/ent/entity"
	"github.com/cloudreve/Cloudreve/v4/ent/file"
	"github.com/cloudreve/Cloudreve/v4/ent/schema"
	"github.com/cloudreve/Cloudreve/v4/ent/share"
	"github.com/cloudreve/Cloudreve/v4/ent/user"
	"github.com/cloudreve/Cloudreve/v4/inventory"
	"github.com/cloudreve/Cloudreve/v4/inventory/types"
	"github.com/cloudreve/Cloudreve/v4/pkg/audit"
	"github.com/cloudreve/Cloudreve/v4/pkg/hashid"
	"github.com/cloudreve/Cloudreve/v4/pkg/serializer"
	"github.com/gin-gonic/gin"
)

type (
	AuditLogEdges struct {
		User   *ent.User   `json:"user,omitempty"`
		File   *ent.File   `json:"file,omitempty"`
		Entity *ent.Entity `json:"entity,omitempty"`
		Share  *ent.Share  `json:"share,omitempty"`
	}

	AuditLogResponse struct {
		ID            int                    `json:"id"`
		CreatedAt     time.Time              `json:"created_at"`
		UpdatedAt     time.Time              `json:"updated_at"`
		Type          int                    `json:"type"`
		CorrelationID string                 `json:"correlation_id,omitempty"`
		IP            string                 `json:"ip,omitempty"`
		Content       *types.AuditLogContent `json:"content,omitempty"`
		Edges         AuditLogEdges          `json:"edges"`
		UserHashID    string                 `json:"user_hash_id,omitempty"`
	}

	ListAuditLogResponse struct {
		Logs       []AuditLogResponse           `json:"logs"`
		Pagination *inventory.PaginationResults `json:"pagination"`
	}

	SingleEventService struct {
		ID int `uri:"id" binding:"required"`
	}
	SingleEventParamCtx struct{}

	CleanupAuditLogService struct {
		NotAfter   time.Time `json:"not_after" binding:"required"`
		Categories []int     `json:"categories"`
	}
	CleanupAuditLogParamCtx struct{}

	ArchiveAuditLogService struct {
		NotBefore  time.Time `json:"not_before" binding:"required"`
		NotAfter   time.Time `json:"not_after" binding:"required"`
		Categories []int     `json:"categories"`
	}
	ArchiveAuditLogParamCtx struct{}

	ArchiveAuditLogResponse struct {
		ID      string    `json:"id"`
		URL     string    `json:"url"`
		Expires time.Time `json:"expires"`
	}

	AuditLogArchiveStatusResponse struct {
		Status audit.ArchiveStatus `json:"status"`
	}

	ArchiveIDParam struct {
		ID string `uri:"id" binding:"required"`
	}
	ArchiveIDParamCtx struct{}

	BatchDeleteEventService struct {
		IDs []int `json:"ids" binding:"required,min=1"`
	}
	BatchDeleteEventParamCtx struct{}
)

func (s *AdminListService) Events(c *gin.Context) (*ListAuditLogResponse, error) {
	dep := dependency.FromContext(c)
	client := dep.AuditLogClient()
	args := &inventory.ListAuditLogArgs{
		PaginationArgs: &inventory.PaginationArgs{
			Page:     s.Page,
			PageSize: s.PageSize,
			OrderBy:  s.OrderBy,
			Order:    inventory.OrderDirection(s.OrderDirection),
		},
	}

	if v := strings.TrimSpace(s.Conditions["user_id"]); v != "" {
		uid, err := parseIDOrHash(dep.HashIDEncoder(), v, hashid.UserID)
		if err != nil {
			return nil, serializer.NewError(serializer.CodeParamErr, "Invalid user ID", err)
		}
		args.UserID = &uid
	}
	if v := strings.TrimSpace(s.Conditions["ip"]); v != "" {
		args.IP = v
	}
	if v := strings.TrimSpace(s.Conditions["correlation_id"]); v != "" {
		args.CorrelationID = v
	}
	if v := strings.TrimSpace(s.Conditions["file_id"]); v != "" {
		fid, err := parseIDOrHash(dep.HashIDEncoder(), v, hashid.FileID)
		if err != nil {
			return nil, serializer.NewError(serializer.CodeParamErr, "Invalid file ID", err)
		}
		args.FileID = &fid
	}
	if v := strings.TrimSpace(s.Conditions["type"]); v != "" {
		parts := strings.Split(v, ",")
		for _, part := range parts {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			t, err := strconv.Atoi(part)
			if err != nil {
				return nil, serializer.NewError(serializer.CodeParamErr, "Invalid event type", err)
			}
			args.Types = append(args.Types, t)
		}
	}

	res, err := client.List(c, args)
	if err != nil {
		return nil, serializer.NewError(serializer.CodeDBError, "Failed to list audit logs", err)
	}

	return &ListAuditLogResponse{
		Logs:       hydrateAuditLogs(c, dep, res.Logs),
		Pagination: res.PaginationResults,
	}, nil
}

func (s *SingleEventService) Get(c *gin.Context) (*AuditLogResponse, error) {
	dep := dependency.FromContext(c)
	entry, err := dep.AuditLogClient().GetByID(c, s.ID)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, serializer.NewError(serializer.CodeNotFound, "Audit log not found", err)
		}
		return nil, serializer.NewError(serializer.CodeDBError, "Failed to get audit log", err)
	}
	hydrated := hydrateAuditLogs(c, dep, []*ent.AuditLog{entry})
	return &hydrated[0], nil
}

func (s *BatchDeleteEventService) DeleteEvents(c *gin.Context) error {
	dep := dependency.FromContext(c)
	if err := dep.AuditLogClient().DeleteByIDs(c, s.IDs...); err != nil {
		return serializer.NewError(serializer.CodeDBError, "Failed to delete audit logs", err)
	}
	return nil
}

func (s *CleanupAuditLogService) Cleanup(c *gin.Context) error {
	dep := dependency.FromContext(c)
	if _, err := dep.AuditLogClient().DeleteBy(c, &inventory.DeleteAuditLogArgs{
		NotAfter:   &s.NotAfter,
		Categories: s.Categories,
	}); err != nil {
		return serializer.NewError(serializer.CodeDBError, "Failed to cleanup audit logs", err)
	}
	return nil
}

func (s *ArchiveAuditLogService) CreateArchive(c *gin.Context) (*ArchiveAuditLogResponse, error) {
	if !s.NotBefore.Before(s.NotAfter) {
		return nil, serializer.NewError(serializer.CodeParamErr, "not_before must be before not_after", nil)
	}
	dep := dependency.FromContext(c)
	job, err := dep.AuditArchiveManager().Create(s.NotBefore, s.NotAfter, s.Categories)
	if err != nil {
		return nil, serializer.NewError(serializer.CodeInternalSetting, "Failed to create archive job", err)
	}
	return &ArchiveAuditLogResponse{
		ID:      job.ID,
		URL:     fmt.Sprintf("/api/v4/admin/event/archive/%s", job.ID),
		Expires: job.ExpiresAt,
	}, nil
}

func DownloadEventArchive(c *gin.Context) {
	id := c.Param("id")
	dep := dependency.FromContext(c)
	job, err := dep.AuditArchiveManager().TryStart(id)
	if err != nil {
		code := http.StatusNotFound
		errCode := serializer.CodeNotFound
		msg := "Archive not found or expired"
		if err == audit.ErrArchiveNotReady {
			code = http.StatusConflict
			errCode = serializer.CodeParamErr
			msg = "Archive has already been downloaded or is in progress"
		}
		c.JSON(code, serializer.ErrWithDetails(c, errCode, msg, err))
		return
	}

	filename := fmt.Sprintf("cloudreve-events-%s.zip", time.Now().UTC().Format("20060102-150405"))
	c.Header("Content-Type", "application/zip")
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	c.Header("Cache-Control", "no-store")
	if err := dep.AuditArchiveManager().StreamZIPWithJob(c.Request.Context(), dep.AuditLogClient(), job, c.Writer); err != nil {
		dep.Logger().Warning("Failed to stream audit log archive %s: %s", id, err)
	}
}

func (s *ArchiveIDParam) Status(c *gin.Context) (*AuditLogArchiveStatusResponse, error) {
	dep := dependency.FromContext(c)
	job, err := dep.AuditArchiveManager().Get(s.ID)
	if err != nil {
		return nil, serializer.NewError(serializer.CodeNotFound, "Archive not found or expired", err)
	}
	return &AuditLogArchiveStatusResponse{Status: job.Status}, nil
}

func (s *ArchiveIDParam) DeleteArchived(c *gin.Context) error {
	dep := dependency.FromContext(c)
	mgr := dep.AuditArchiveManager()
	job, err := mgr.Get(s.ID)
	if err != nil {
		return serializer.NewError(serializer.CodeNotFound, "Archive not found or expired", err)
	}
	if job.Status != audit.ArchiveStatusCompleted {
		return serializer.NewError(serializer.CodeParamErr, "Archive has not completed downloading yet", audit.ErrArchiveNotReady)
	}
	if job.MaxID > 0 {
		maxID := job.MaxID
		if _, err := dep.AuditLogClient().DeleteBy(c, &inventory.DeleteAuditLogArgs{
			NotBefore:  &job.NotBefore,
			NotAfter:   &job.NotAfter,
			MaxID:      &maxID,
			Categories: job.Categories,
		}); err != nil {
			return serializer.NewError(serializer.CodeDBError, "Failed to delete archived audit logs", err)
		}
	}
	mgr.Delete(s.ID)
	return nil
}

func hydrateAuditLogs(c *gin.Context, dep dependency.Dep, logs []*ent.AuditLog) []AuditLogResponse {
	if len(logs) == 0 {
		return []AuditLogResponse{}
	}
	db := dep.DBClient()
	hasher := dep.HashIDEncoder()

	userIDSet := make(map[int]struct{})
	fileIDSet := make(map[int]struct{})
	entityIDSet := make(map[int]struct{})
	shareIDSet := make(map[int]struct{})

	for _, l := range logs {
		if l.UserID != nil && *l.UserID > 0 {
			userIDSet[*l.UserID] = struct{}{}
		}
		if l.FileID != nil && *l.FileID > 0 {
			fileIDSet[*l.FileID] = struct{}{}
		}
		if l.EntityID != nil && *l.EntityID > 0 {
			entityIDSet[*l.EntityID] = struct{}{}
		}
		if l.ShareID != nil && *l.ShareID > 0 {
			shareIDSet[*l.ShareID] = struct{}{}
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

	filesMap := make(map[int]*ent.File)
	if ids := mapKeys(fileIDSet); len(ids) > 0 {
		if rows, err := db.File.Query().Where(file.IDIn(ids...)).All(queryCtx); err == nil {
			for _, row := range rows {
				filesMap[row.ID] = row
			}
		}
	}

	entitiesMap := make(map[int]*ent.Entity)
	if ids := mapKeys(entityIDSet); len(ids) > 0 {
		if rows, err := db.Entity.Query().Where(entity.IDIn(ids...)).All(queryCtx); err == nil {
			for _, row := range rows {
				entitiesMap[row.ID] = row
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

	out := make([]AuditLogResponse, 0, len(logs))
	for _, l := range logs {
		item := AuditLogResponse{
			ID:            l.ID,
			CreatedAt:     l.CreatedAt,
			UpdatedAt:     l.UpdatedAt,
			Type:          l.Type,
			CorrelationID: l.CorrelationID,
			IP:            l.IP,
			Content:       l.Content,
		}
		if l.UserID != nil {
			if u, ok := usersMap[*l.UserID]; ok {
				item.Edges.User = u
				item.UserHashID = hashid.EncodeUserID(hasher, u.ID)
			}
		}
		if l.FileID != nil {
			if f, ok := filesMap[*l.FileID]; ok {
				item.Edges.File = f
			}
		}
		if l.EntityID != nil {
			if e, ok := entitiesMap[*l.EntityID]; ok {
				item.Edges.Entity = e
			}
		}
		if l.ShareID != nil {
			if sh, ok := sharesMap[*l.ShareID]; ok {
				item.Edges.Share = sh
			}
		}
		out = append(out, item)
	}
	return out
}

func parseIDOrHash(hasher hashid.Encoder, raw string, idType int) (int, error) {
	if id, err := strconv.Atoi(raw); err == nil {
		return id, nil
	}
	return hasher.Decode(raw, idType)
}

func mapKeys(m map[int]struct{}) []int {
	if len(m) == 0 {
		return nil
	}
	out := make([]int, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
