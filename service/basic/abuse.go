package basic

import (
	"context"
	"strings"

	"github.com/cloudreve/Cloudreve/v4/application/dependency"
	"github.com/cloudreve/Cloudreve/v4/ent"
	"github.com/cloudreve/Cloudreve/v4/inventory"
	"github.com/cloudreve/Cloudreve/v4/inventory/types"
	"github.com/cloudreve/Cloudreve/v4/pkg/audit"
	"github.com/cloudreve/Cloudreve/v4/pkg/hashid"
	"github.com/cloudreve/Cloudreve/v4/pkg/serializer"
	"github.com/gin-gonic/gin"
)

type (
	CreateAbuseReportService struct {
		FileURI     string `json:"file_uri" binding:"max=4096"`
		Category    int    `json:"category" binding:"min=0,max=3"`
		Description string `json:"description" binding:"max=2000"`
		ShareID     string `json:"share_id"`
		UserID      string `json:"user_id"`
	}
	CreateAbuseReportParamCtx struct{}
)

// Submit submits an abuse report for a share link or user.
func (s *CreateAbuseReportService) Submit(c *gin.Context) error {
	dep := dependency.FromContext(c)
	hasher := dep.HashIDEncoder()

	shareHash := strings.TrimSpace(s.ShareID)
	userHash := strings.TrimSpace(s.UserID)
	if shareHash == "" && userHash == "" {
		return serializer.NewError(serializer.CodeParamErr, "Either share_id or user_id is required", nil)
	}

	args := &inventory.AbuseReportArgs{
		FileURI:     strings.TrimSpace(s.FileURI),
		Category:    s.Category,
		Description: strings.TrimSpace(s.Description),
	}

	if u := inventory.UserFromContext(c); u != nil && !inventory.IsAnonymousUser(u) && u.ID > 0 {
		uid := u.ID
		args.ReporterID = &uid
	}

	if shareHash != "" {
		sid, err := hasher.Decode(shareHash, hashid.ShareID)
		if err != nil {
			return serializer.NewError(serializer.CodeParamErr, "Invalid share_id", err)
		}
		args.ShareID = &sid

		// Resolve share owner as reported user and reject non-existent shares.
		shareCtx := context.WithValue(c, inventory.LoadShareUser{}, true)
		sh, err := dep.ShareClient().GetByID(shareCtx, sid)
		if err != nil {
			if ent.IsNotFound(err) {
				return serializer.NewError(serializer.CodeNotFound, "Share not found", err)
			}
			return serializer.NewError(serializer.CodeDBError, "Failed to query share", err)
		}
		if sh != nil && sh.Edges.User != nil && sh.Edges.User.ID > 0 {
			ownerID := sh.Edges.User.ID
			args.ReportedUserID = &ownerID
		}
	}

	if userHash != "" && args.ReportedUserID == nil {
		uid, err := hasher.Decode(userHash, hashid.UserID)
		if err != nil {
			return serializer.NewError(serializer.CodeParamErr, "Invalid user_id", err)
		}
		if _, err := dep.UserClient().GetByID(c, uid); err != nil {
			if ent.IsNotFound(err) {
				return serializer.NewError(serializer.CodeNotFound, "User not found", err)
			}
			return serializer.NewError(serializer.CodeDBError, "Failed to query user", err)
		}
		args.ReportedUserID = &uid
	}

	if _, err := dep.AbuseReportClient().Create(c, args); err != nil {
		return serializer.NewError(serializer.CodeDBError, "Failed to submit abuse report", err)
	}

	opts := []audit.Option{
		audit.WithContent(&types.AuditLogContent{
			Category: s.Category,
			Reason:   args.Description,
			From:     args.FileURI,
		}),
	}
	if args.ShareID != nil {
		opts = append(opts, audit.WithShareID(*args.ShareID))
	}
	dep.AuditRecorder().RecordEvent(c, types.AuditLogReportAbuse, opts...)

	return nil
}
