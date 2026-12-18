package explorer

import (
	"fmt"
	"strconv"
	"time"

	"github.com/cloudreve/Cloudreve/v4/application/dependency"
	"github.com/cloudreve/Cloudreve/v4/ent"
	"github.com/cloudreve/Cloudreve/v4/ent/schema"
	"github.com/cloudreve/Cloudreve/v4/ent/user"
	"github.com/cloudreve/Cloudreve/v4/inventory"
	"github.com/cloudreve/Cloudreve/v4/inventory/types"
	"github.com/cloudreve/Cloudreve/v4/pkg/filemanager/fs"
	"github.com/cloudreve/Cloudreve/v4/pkg/filemanager/fs/dbfs"
	"github.com/cloudreve/Cloudreve/v4/pkg/filemanager/manager"
	"github.com/cloudreve/Cloudreve/v4/pkg/hashid"
	"github.com/cloudreve/Cloudreve/v4/pkg/serializer"
	"github.com/gin-gonic/gin"
)

type (
	FileActivitiesService struct {
		Uri           string `form:"uri" binding:"required"`
		PageSize      int    `form:"page_size"`
		NextPageToken string `form:"next_page_token"`
		Filter        string `form:"filter"`
	}
	FileActivitiesParamCtx struct{}

	FileActivityUser struct {
		ID        string    `json:"id"`
		Nickname  string    `json:"nickname"`
		CreatedAt time.Time `json:"created_at"`
	}

	FileActivityItem struct {
		ID        string                 `json:"id"`
		CreatedAt time.Time              `json:"created_at"`
		Content   *types.AuditLogContent `json:"content"`
		User      *FileActivityUser      `json:"user,omitempty"`
		VersionID string                 `json:"version_id,omitempty"`
	}

	FileActivitiesResponse struct {
		Activities []FileActivityItem           `json:"activities"`
		Pagination *inventory.PaginationResults `json:"pagination"`
	}
)

var (
	activityUpdateTypes = []int{
		int(types.AuditLogFileCreate),
		int(types.AuditLogFileImported),
		int(types.AuditLogFileRename),
		int(types.AuditLogSetFilePermission),
		int(types.AuditLogEntityUploaded),
		int(types.AuditLogCopyFrom),
		int(types.AuditLogCopyTo),
		int(types.AuditLogMoveTo),
		int(types.AuditLogMoveToTrash),
		int(types.AuditLogDeleteFile),
		int(types.AuditLogSetCurrentVersion),
		int(types.AuditLogDeleteVersion),
		int(types.AuditLogUpdateMetadata),
		int(types.AuditLogMount),
		int(types.AuditLogRelocate),
		int(types.AuditLogCreateArchive),
		int(types.AuditLogExtractArchive),
		int(types.AuditLogShare),
		int(types.AuditLogEditShare),
		int(types.AuditLogDeleteShare),
	}
	activityReadTypes = []int{
		int(types.AuditLogEntityDownloaded),
		int(types.AuditLogGetDirectLink),
		int(types.AuditLogThumbGenerated),
	}
)

func (s *FileActivitiesService) List(c *gin.Context) (*FileActivitiesResponse, error) {
	dep := dependency.FromContext(c)
	requester := inventory.UserFromContext(c)
	m := manager.NewFileManager(dep, requester)
	defer m.Recycle()

	uri, err := fs.NewUriFromString(s.Uri)
	if err != nil {
		return nil, serializer.NewError(serializer.CodeParamErr, "unknown uri", err)
	}

	target, err := m.Get(c, uri, dbfs.WithNotRoot())
	if err != nil {
		return nil, fmt.Errorf("failed to get file: %w", err)
	}

	pageSize := s.PageSize
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 20
	}

	var beforeID int
	if s.NextPageToken != "" {
		if id, err := strconv.Atoi(s.NextPageToken); err == nil && id > 0 {
			beforeID = id
		}
	}

	var filterTypes []int
	var filterUserID *int
	switch s.Filter {
	case "updates":
		filterTypes = activityUpdateTypes
	case "reads":
		filterTypes = activityReadTypes
	case "my":
		if requester != nil && requester.ID > 0 {
			uid := requester.ID
			filterUserID = &uid
		}
	}

	// Fetch one extra record to determine whether another page exists.
	rows, err := dep.AuditLogClient().ListByFile(c, target.ID(), filterTypes, filterUserID, beforeID, pageSize+1)
	if err != nil {
		return nil, serializer.NewError(serializer.CodeDBError, "Failed to query file activities", err)
	}

	hasMore := len(rows) > pageSize
	if hasMore {
		rows = rows[:pageSize]
	}

	userIDSet := make(map[int]struct{})
	for _, r := range rows {
		if r.UserID != nil && *r.UserID > 0 {
			userIDSet[*r.UserID] = struct{}{}
		}
	}
	userIDs := make([]int, 0, len(userIDSet))
	for id := range userIDSet {
		userIDs = append(userIDs, id)
	}

	usersMap := make(map[int]*ent.User)
	if len(userIDs) > 0 {
		queryCtx := schema.SkipSoftDelete(c)
		if users, err := dep.DBClient().User.Query().Where(user.IDIn(userIDs...)).All(queryCtx); err == nil {
			for _, u := range users {
				usersMap[u.ID] = u
			}
		}
	}

	hasher := dep.HashIDEncoder()
	items := make([]FileActivityItem, 0, len(rows))
	for _, r := range rows {
		content := &types.AuditLogContent{Category: r.Type}
		if r.Content != nil {
			cp := *r.Content
			cp.Category = r.Type
			// Strip sensitive network metadata from user-facing activity feed.
			cp.UserAgent = ""
			content = &cp
		}

		item := FileActivityItem{
			ID:        strconv.Itoa(r.ID),
			CreatedAt: r.CreatedAt,
			Content:   content,
		}
		if r.EntityID != nil && *r.EntityID > 0 {
			item.VersionID = strconv.Itoa(*r.EntityID)
		}
		if r.UserID != nil {
			if u, ok := usersMap[*r.UserID]; ok {
				item.User = &FileActivityUser{
					ID:        hashid.EncodeUserID(hasher, u.ID),
					Nickname:  u.Nick,
					CreatedAt: u.CreatedAt,
				}
			}
		}
		items = append(items, item)
	}

	var nextToken string
	if hasMore && len(rows) > 0 {
		nextToken = strconv.Itoa(rows[len(rows)-1].ID)
	}

	return &FileActivitiesResponse{
		Activities: items,
		Pagination: &inventory.PaginationResults{
			PageSize:      pageSize,
			NextPageToken: nextToken,
			IsCursor:      true,
		},
	}, nil
}
