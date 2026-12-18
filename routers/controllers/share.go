package controllers

import (
	"net/http"
	"strconv"

	"github.com/cloudreve/Cloudreve/v4/application/dependency"
	"github.com/cloudreve/Cloudreve/v4/inventory/types"
	"github.com/cloudreve/Cloudreve/v4/pkg/audit"
	"github.com/cloudreve/Cloudreve/v4/pkg/hashid"
	"github.com/cloudreve/Cloudreve/v4/pkg/serializer"
	"github.com/cloudreve/Cloudreve/v4/service/share"
	"github.com/gin-gonic/gin"
)

// CreateShare 创建分享
func CreateShare(c *gin.Context) {
	service := ParametersFromContext[*share.ShareCreateService](c, share.ShareCreateParamCtx{})
	uri, err := service.Upsert(c, 0)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		return
	}

	dependency.FromContext(c).AuditRecorder().RecordEvent(c, types.AuditLogShare, audit.WithContent(&types.AuditLogContent{
		From: service.Uri,
	}))
	c.JSON(200, serializer.Response{Data: uri})
}

// EditShare 编辑分享
func EditShare(c *gin.Context) {
	service := ParametersFromContext[*share.ShareCreateService](c, share.ShareCreateParamCtx{})
	uri, err := service.Upsert(c, hashid.FromContext(c))
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		return
	}

	dependency.FromContext(c).AuditRecorder().RecordEvent(c, types.AuditLogEditShare, audit.WithShareID(hashid.FromContext(c)), audit.WithContent(&types.AuditLogContent{
		From: service.Uri,
	}))
	c.JSON(200, serializer.Response{Data: uri})
}

// GetShare 查看分享
func GetShare(c *gin.Context) {
	service := ParametersFromContext[*share.ShareInfoService](c, share.ShareInfoParamCtx{})
	info, err := service.Get(c)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		return
	}

	dependency.FromContext(c).AuditRecorder().RecordEvent(c, types.AuditLogShareLinkViewed, audit.WithShareID(hashid.FromContext(c)))
	c.JSON(200, serializer.Response{Data: info})
}

// ListShare 列出分享
func ListShare(c *gin.Context) {
	service := ParametersFromContext[*share.ListShareService](c, share.ListShareParamCtx{})
	resp, err := service.List(c)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		c.Abort()
		return
	}

	if resp != nil {
		c.JSON(200, serializer.Response{
			Data: resp,
		})
	}
}

// DeleteShare 删除分享
func DeleteShare(c *gin.Context) {
	err := share.DeleteShare(c, hashid.FromContext(c))
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		return
	}

	dependency.FromContext(c).AuditRecorder().RecordEvent(c, types.AuditLogDeleteShare, audit.WithShareID(hashid.FromContext(c)))
	c.JSON(200, serializer.Response{})
}

func BatchDeleteShare(c *gin.Context) {
	service := ParametersFromContext[*share.BatchDeleteShareService](c, share.BatchDeleteParamCtx{})
	err := service.Delete(c)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		return
	}

	dependency.FromContext(c).AuditRecorder().RecordEvent(c, types.AuditLogDeleteShare, audit.WithContent(&types.AuditLogContent{
		Exts: map[string]string{"count": strconv.Itoa(len(service.ShareIDs))},
	}))
	c.JSON(200, serializer.Response{})
}

func ShareRedirect(c *gin.Context) {
	service := ParametersFromContext[*share.ShortLinkRedirectService](c, share.ShortLinkRedirectParamCtx{})
	c.Redirect(http.StatusFound, service.RedirectTo(c))
}
