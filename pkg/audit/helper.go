package audit

import (
	"context"

	"github.com/cloudreve/Cloudreve/v4/inventory"
	"github.com/cloudreve/Cloudreve/v4/inventory/types"
	"github.com/cloudreve/Cloudreve/v4/pkg/logging"
	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid"
)

// Option customizes an AuditLogArgs before it is recorded.
type Option func(*inventory.AuditLogArgs)

func WithUserID(id int) Option {
	return func(a *inventory.AuditLogArgs) {
		if id > 0 {
			a.UserID = &id
		}
	}
}

func WithFileID(id int) Option {
	return func(a *inventory.AuditLogArgs) {
		if id > 0 {
			a.FileID = &id
		}
	}
}

func WithEntityID(id int) Option {
	return func(a *inventory.AuditLogArgs) {
		if id > 0 {
			a.EntityID = &id
		}
	}
}

func WithShareID(id int) Option {
	return func(a *inventory.AuditLogArgs) {
		if id > 0 {
			a.ShareID = &id
		}
	}
}

func WithIP(ip string) Option {
	return func(a *inventory.AuditLogArgs) {
		a.IP = ip
	}
}

func WithCorrelationID(cid string) Option {
	return func(a *inventory.AuditLogArgs) {
		a.CorrelationID = cid
	}
}

func WithContent(content *types.AuditLogContent) Option {
	return func(a *inventory.AuditLogArgs) {
		if content == nil {
			a.Content = nil
			return
		}
		cp := *content
		if cp.UserAgent == "" && a.Content != nil {
			cp.UserAgent = a.Content.UserAgent
		}
		a.Content = &cp
	}
}

// BuildArgs builds an AuditLogArgs pre-populated with context metadata (user, IP, UA, correlation ID).
func BuildArgs(ctx context.Context, eventType types.AuditLogType, opts ...Option) *inventory.AuditLogArgs {
	args := &inventory.AuditLogArgs{
		Type:    eventType,
		Content: &types.AuditLogContent{},
	}
	if ctx != nil {
		if cid := logging.CorrelationID(ctx); cid != uuid.Nil {
			args.CorrelationID = cid.String()
		}
		if u := inventory.UserFromContext(ctx); u != nil && u.ID > 0 {
			uid := u.ID
			args.UserID = &uid
		}
		if gc, ok := ctx.(*gin.Context); ok && gc != nil {
			args.IP = gc.ClientIP()
			if gc.Request != nil {
				ua := gc.Request.UserAgent()
				if len(ua) > 512 {
					ua = ua[:512]
				}
				args.Content.UserAgent = ua
			}
		}
	}
	for _, opt := range opts {
		if opt != nil {
			opt(args)
		}
	}
	return args
}

// RecordEvent is a convenience wrapper around Recorder.Record(ctx, BuildArgs(...)).
func (r *Recorder) RecordEvent(ctx context.Context, eventType types.AuditLogType, opts ...Option) {
	if r == nil {
		return
	}
	r.Record(ctx, BuildArgs(ctx, eventType, opts...))
}
