package admin

import (
	"context"
	"sort"
	"time"

	"github.com/cloudreve/Cloudreve/v4/application/dependency"
	"github.com/cloudreve/Cloudreve/v4/ent"
	"github.com/cloudreve/Cloudreve/v4/inventory"
	"github.com/cloudreve/Cloudreve/v4/pkg/filemanager/manager"
	"github.com/cloudreve/Cloudreve/v4/pkg/serializer"
	"github.com/gin-gonic/gin"
)

type (
	PolicySHA256BackfillActionService struct {
		Action string `json:"action" binding:"required,oneof=start cancel"`
	}
	PolicySHA256BackfillActionParamCtx struct{}

	ListDuplicateEntitiesService struct {
		PolicyID int `json:"policy_id"`
		Page     int `json:"page"`
		PageSize int `json:"page_size"`
	}
	ListDuplicateEntitiesParamCtx struct{}

	DuplicateEntityFile struct {
		ID      int    `json:"id"`
		Name    string `json:"name"`
		OwnerID int    `json:"owner_id"`
		Owner   string `json:"owner_email,omitempty"`
	}

	DuplicateEntityItem struct {
		ID             int                   `json:"id"`
		Source         string                `json:"source"`
		Size           int64                 `json:"size"`
		ReferenceCount int                   `json:"reference_count"`
		StoragePolicy  int                   `json:"storage_policy_id"`
		PolicyName     string                `json:"policy_name,omitempty"`
		CreatedAt      time.Time             `json:"created_at"`
		Files          []DuplicateEntityFile `json:"files"`
	}

	DuplicateEntityGroup struct {
		SHA256          string                `json:"sha256"`
		SHA1            string                `json:"sha1,omitempty"`
		Size            int64                 `json:"size"`
		StoragePolicyID int                   `json:"storage_policy_id"`
		PolicyName      string                `json:"policy_name,omitempty"`
		Count           int                   `json:"count"`
		ReclaimableSize int64                 `json:"reclaimable_size"`
		Entities        []DuplicateEntityItem `json:"entities"`
	}

	DuplicateEntitiesSummary struct {
		TotalGroups            int   `json:"total_groups"`
		TotalRedundantEntities int   `json:"total_redundant_entities"`
		ReclaimableSize        int64 `json:"reclaimable_size"`
		HashedEntities         int   `json:"hashed_entities"`
		UnhashedEntities       int   `json:"unhashed_entities"`
		EncryptedEntities      int   `json:"encrypted_entities"`
	}

	ListDuplicateEntitiesResponse struct {
		Summary    DuplicateEntitiesSummary    `json:"summary"`
		Groups     []DuplicateEntityGroup      `json:"groups"`
		Pagination inventory.PaginationResults `json:"pagination"`
	}
)

func GetPolicySHA256BackfillStatus(policyID int) (manager.SHA256BackfillStatus, error) {
	return manager.GetSHA256BackfillStatus(policyID), nil
}

func (s *PolicySHA256BackfillActionService) Execute(c *gin.Context, policyID int) (manager.SHA256BackfillStatus, error) {
	dep := dependency.FromContext(c)

	if s.Action == "cancel" {
		return manager.CancelSHA256Backfill(policyID), nil
	}

	// Verify storage policy exists
	if _, err := dep.StoragePolicyClient().GetPolicyByID(c, policyID); err != nil {
		return manager.SHA256BackfillStatus{}, serializer.NewError(serializer.CodeNotFound, "Storage policy not found", err)
	}

	st, err := manager.StartSHA256Backfill(dep, policyID)
	if err != nil {
		return manager.SHA256BackfillStatus{}, serializer.NewError(serializer.CodeInternalSetting, "Failed to start SHA-256 backfill", err)
	}
	return st, nil
}

func (s *ListDuplicateEntitiesService) List(c *gin.Context) (*ListDuplicateEntitiesResponse, error) {
	dep := dependency.FromContext(c)
	fileClient := dep.FileClient()

	pageSize := s.PageSize
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 20
	}
	page := s.Page
	if page < 0 {
		page = 0
	}

	entities, err := fileClient.ListVersionEntitiesForHashSummary(c, s.PolicyID)
	if err != nil {
		return nil, serializer.NewError(serializer.CodeDBError, "Failed to query entities", err)
	}

	type groupKey struct {
		policyID int
		size     int64
		sha256   string
	}

	summary := DuplicateEntitiesSummary{}
	grouped := make(map[groupKey][]*ent.Entity)
	for _, e := range entities {
		if e.ReferenceCount <= 0 {
			continue
		}
		if e.Props != nil && e.Props.EncryptMetadata != nil {
			summary.EncryptedEntities++
			continue
		}
		if e.Props == nil || e.Props.SHA256 == "" {
			summary.UnhashedEntities++
			continue
		}
		summary.HashedEntities++
		k := groupKey{
			policyID: e.StoragePolicyEntities,
			size:     e.Size,
			sha256:   e.Props.SHA256,
		}
		grouped[k] = append(grouped[k], e)
	}

	type rawGroup struct {
		key             groupKey
		sha1            string
		reclaimableSize int64
		entityIDs       []int
	}

	dupGroups := make([]rawGroup, 0)
	for k, list := range grouped {
		if len(list) < 2 {
			continue
		}
		reclaimable := k.size * int64(len(list)-1)
		summary.TotalGroups++
		summary.TotalRedundantEntities += len(list) - 1
		summary.ReclaimableSize += reclaimable

		ids := make([]int, 0, len(list))
		sha1Val := ""
		for _, item := range list {
			ids = append(ids, item.ID)
			if sha1Val == "" && item.Props != nil {
				sha1Val = item.Props.SHA1
			}
		}
		dupGroups = append(dupGroups, rawGroup{
			key:             k,
			sha1:            sha1Val,
			reclaimableSize: reclaimable,
			entityIDs:       ids,
		})
	}

	// Sort by reclaimable space descending, then by count descending
	sort.Slice(dupGroups, func(i, j int) bool {
		if dupGroups[i].reclaimableSize != dupGroups[j].reclaimableSize {
			return dupGroups[i].reclaimableSize > dupGroups[j].reclaimableSize
		}
		return len(dupGroups[i].entityIDs) > len(dupGroups[j].entityIDs)
	})

	totalGroups := len(dupGroups)
	start := page * pageSize
	end := start + pageSize
	if start > totalGroups {
		start = totalGroups
	}
	if end > totalGroups {
		end = totalGroups
	}
	pageGroups := dupGroups[start:end]

	// Eager-load full entity details (files, owner, policy) ONLY for the current page
	pageEntityIDs := make([]int, 0)
	for _, g := range pageGroups {
		pageEntityIDs = append(pageEntityIDs, g.entityIDs...)
	}

	entityMap := make(map[int]*ent.Entity, len(pageEntityIDs))
	if len(pageEntityIDs) > 0 {
		loadCtx := context.WithValue(c, inventory.LoadEntityFile{}, true)
		loadCtx = context.WithValue(loadCtx, inventory.LoadFileUser{}, true)
		loadCtx = context.WithValue(loadCtx, inventory.LoadEntityStoragePolicy{}, true)
		loadCtx = context.WithValue(loadCtx, inventory.LoadEntityUser{}, true)
		for p := 0; p >= 0; {
			batch, nextPage, batchErr := fileClient.GetEntitiesByIDs(loadCtx, pageEntityIDs, p)
			if batchErr != nil {
				break
			}
			for _, e := range batch {
				entityMap[e.ID] = e
			}
			p = nextPage
		}
	}

	resGroups := make([]DuplicateEntityGroup, 0, len(pageGroups))
	for _, g := range pageGroups {
		items := make([]DuplicateEntityItem, 0, len(g.entityIDs))
		policyName := ""
		for _, eid := range g.entityIDs {
			e, ok := entityMap[eid]
			if !ok {
				continue
			}
			pName := ""
			if e.Edges.StoragePolicy != nil {
				pName = e.Edges.StoragePolicy.Name
				if policyName == "" {
					policyName = pName
				}
			}
			files := make([]DuplicateEntityFile, 0, len(e.Edges.File))
			for _, f := range e.Edges.File {
				ownerEmail := ""
				if f.Edges.Owner != nil {
					ownerEmail = f.Edges.Owner.Email
				} else if e.Edges.User != nil && e.Edges.User.ID == f.OwnerID {
					ownerEmail = e.Edges.User.Email
				}
				files = append(files, DuplicateEntityFile{
					ID:      f.ID,
					Name:    f.Name,
					OwnerID: f.OwnerID,
					Owner:   ownerEmail,
				})
			}
			items = append(items, DuplicateEntityItem{
				ID:             e.ID,
				Source:         e.Source,
				Size:           e.Size,
				ReferenceCount: e.ReferenceCount,
				StoragePolicy:  e.StoragePolicyEntities,
				PolicyName:     pName,
				CreatedAt:      e.CreatedAt,
				Files:          files,
			})
		}
		resGroups = append(resGroups, DuplicateEntityGroup{
			SHA256:          g.key.sha256,
			SHA1:            g.sha1,
			Size:            g.key.size,
			StoragePolicyID: g.key.policyID,
			PolicyName:      policyName,
			Count:           len(items),
			ReclaimableSize: g.reclaimableSize,
			Entities:        items,
		})
	}

	return &ListDuplicateEntitiesResponse{
		Summary: summary,
		Groups:  resGroups,
		Pagination: inventory.PaginationResults{
			TotalItems: totalGroups,
			Page:       page,
			PageSize:   pageSize,
		},
	}, nil
}
