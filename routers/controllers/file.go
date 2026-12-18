package controllers

import (
	"github.com/cloudreve/Cloudreve/v4/application/dependency"
	"github.com/cloudreve/Cloudreve/v4/inventory"
	"github.com/cloudreve/Cloudreve/v4/inventory/types"
	"github.com/cloudreve/Cloudreve/v4/pkg/audit"
	"github.com/cloudreve/Cloudreve/v4/pkg/filemanager/fs"
	"github.com/cloudreve/Cloudreve/v4/pkg/filemanager/fs/dbfs"
	"github.com/cloudreve/Cloudreve/v4/pkg/filemanager/manager"
	"github.com/cloudreve/Cloudreve/v4/pkg/hashid"
	"github.com/cloudreve/Cloudreve/v4/pkg/request"
	"github.com/cloudreve/Cloudreve/v4/pkg/serializer"
	"github.com/cloudreve/Cloudreve/v4/service/explorer"
	"github.com/gin-gonic/gin"
)

func resolveFileID(c *gin.Context, uriStr string) int {
	uri, err := fs.NewUriFromString(uriStr)
	if err != nil {
		return 0
	}
	user := inventory.UserFromContext(c)
	if user == nil {
		return 0
	}
	fm := manager.NewFileManager(dependency.FromContext(c), user)
	defer fm.Recycle()
	f, err := fm.Get(c, uri, dbfs.WithNotRoot())
	if err != nil || f == nil {
		return 0
	}
	return f.ID()
}

func recordFileEvent(c *gin.Context, ev types.AuditLogType, uriStr string, content *types.AuditLogContent) {
	if content == nil {
		content = &types.AuditLogContent{}
	}
	if content.Category == 0 {
		content.Category = int(ev)
	}
	opts := []audit.Option{audit.WithContent(content)}
	if fid := resolveFileID(c, uriStr); fid > 0 {
		opts = append(opts, audit.WithFileID(fid))
	}
	dependency.FromContext(c).AuditRecorder().RecordEvent(c, ev, opts...)
}

func recordFileIDEvent(c *gin.Context, ev types.AuditLogType, fileID int, content *types.AuditLogContent) {
	if content == nil {
		content = &types.AuditLogContent{}
	}
	if content.Category == 0 {
		content.Category = int(ev)
	}
	opts := []audit.Option{audit.WithContent(content)}
	if fileID > 0 {
		opts = append(opts, audit.WithFileID(fileID))
	}
	dependency.FromContext(c).AuditRecorder().RecordEvent(c, ev, opts...)
}

func DownloadArchive(c *gin.Context) {
	service := ParametersFromContext[*explorer.ArchiveService](c, explorer.ArchiveParamCtx{})
	err := service.DownloadArchived(c)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		c.Abort()
		return
	}
}

// CreateArchive 创建文件压缩任务
func CreateArchive(c *gin.Context) {
	service := ParametersFromContext[*explorer.ArchiveWorkflowService](c, explorer.CreateArchiveParamCtx{})
	resp, err := service.CreateCompressTask(c)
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

// CreateRelocate 创建存储策略转移任务
func CreateRelocate(c *gin.Context) {
	service := ParametersFromContext[*explorer.RelocateWorkflowService](c, explorer.CreateRelocateParamCtx{})
	resp, err := service.CreateRelocateTask(c)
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

// ImportFiles imports files
func ImportFiles(c *gin.Context) {
	service := ParametersFromContext[*explorer.ImportWorkflowService](c, explorer.CreateImportParamCtx{})
	resp, err := service.CreateImportTask(c)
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

// CreateRemoteDownload creates remote download task
func CreateRemoteDownload(c *gin.Context) {
	service := ParametersFromContext[*explorer.DownloadWorkflowService](c, explorer.CreateDownloadParamCtx{})
	resp, err := service.CreateDownloadTask(c)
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

// RebuildFTSIndex rebuilds full text search index for files
func RebuildFTSIndex(c *gin.Context) {
	service := ParametersFromContext[*explorer.RebuildFTSIndexWorkflowService](c, explorer.CreateRebuildFTSIndexParamCtx{})
	resp, err := service.CreateRebuildFTSIndexTask(c)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		c.Abort()
		return
	}

	c.JSON(200, serializer.Response{
		Data: resp,
	})
}

// ExtractArchive creates extract archive task
func ExtractArchive(c *gin.Context) {
	service := ParametersFromContext[*explorer.ArchiveWorkflowService](c, explorer.CreateArchiveParamCtx{})
	resp, err := service.CreateExtractTask(c)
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

// AnonymousPermLink 文件中转后的永久直链接
func AnonymousPermLink(download bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		name := c.Param("name")
		if err := explorer.RedirectDirectLink(c, name, download); err != nil {
			c.JSON(404, serializer.Err(c, err))
			c.Abort()
			return
		}
	}
}

// GetSource 获取文件的外链地址
func GetSource(c *gin.Context) {
	service := ParametersFromContext[*explorer.GetDirectLinkService](c, explorer.GetDirectLinkParamCtx{})
	res, err := service.Get(c)
	if err != nil && len(res) == 0 {
		c.JSON(200, serializer.Err(c, err))
		c.Abort()
		return
	}

	if err != nil {
		// Not fully completed
		errResp := serializer.Err(c, err)
		errResp.Data = res
		c.JSON(200, errResp)
		return
	}

	for _, uriStr := range service.Uris {
		recordFileEvent(c, types.AuditLogGetDirectLink, uriStr, &types.AuditLogContent{From: uriStr})
	}
	c.JSON(200, serializer.Response{Data: res})
}

func DeleteDirectLink(c *gin.Context) {
	err := explorer.DeleteDirectLink(c)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		return
	}

	dependency.FromContext(c).AuditRecorder().RecordEvent(c, types.AuditLogDeleteDirectLink, audit.WithContent(&types.AuditLogContent{
		DirectLinkID: c.Param("id"),
	}))
	c.JSON(200, serializer.Response{})
}

// Thumb 获取文件缩略图
func Thumb(c *gin.Context) {
	service := ParametersFromContext[*explorer.FileThumbService](c, explorer.FileThumbParameterCtx{})
	res, err := service.Get(c)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		c.Abort()
		return
	}

	if res != nil {
		recordFileEvent(c, types.AuditLogThumbGenerated, service.Uri, &types.AuditLogContent{From: service.Uri})
	}
	c.JSON(200, serializer.Response{Data: res})
}

// FileURL get temporary file url for preview or download
func FileURL(c *gin.Context) {
	service := ParametersFromContext[*explorer.FileURLService](c, explorer.FileURLParameterCtx{})
	resp, err := service.Get(c)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		c.Abort()
		return
	}

	if resp != nil {
		for _, uriStr := range service.Uris {
			recordFileEvent(c, types.AuditLogEntityDownloaded, uriStr, &types.AuditLogContent{From: uriStr})
		}
		c.JSON(200, serializer.Response{
			Data: resp,
		})
	}
}

// ServeEntity download entity content
func ServeEntity(c *gin.Context) {
	service := ParametersFromContext[*explorer.EntityDownloadService](c, explorer.EntityDownloadParameterCtx{})
	err := service.Serve(c)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		c.Abort()
		return
	}
}

// CreateViewerSession creates a viewer session
func CreateViewerSession(c *gin.Context) {
	service := ParametersFromContext[*explorer.CreateViewerSessionService](c, explorer.CreateViewerSessionParamCtx{})
	resp, err := service.Create(c)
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

// PutContent 更新文件内容
func PutContent(c *gin.Context) {
	service := ParametersFromContext[*explorer.FileUpdateService](c, explorer.FileUpdateParameterCtx{})
	res, err := service.PutContent(c, nil)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		request.BlackHole(c.Request.Body)
		c.Abort()
		return
	}

	if res != nil {
		dep := dependency.FromContext(c)
		fid := 0
		if id, dErr := dep.HashIDEncoder().Decode(res.ID, hashid.FileID); dErr == nil {
			fid = id
		}
		recordFileIDEvent(c, types.AuditLogEntityUploaded, fid, &types.AuditLogContent{From: res.Path})
	}
	c.JSON(200, serializer.Response{Data: res})
}

// FileUpload 本地策略文件上传
func FileUpload(c *gin.Context) {
	service := ParametersFromContext[*explorer.UploadService](c, explorer.UploadParameterCtx{})
	err := service.LocalUpload(c)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		request.BlackHole(c.Request.Body)
		c.Abort()
		return
	}

	c.JSON(200, serializer.Response{})
}

// DeleteUploadSession 删除上传会话
func DeleteUploadSession(c *gin.Context) {
	service := ParametersFromContext[*explorer.DeleteUploadSessionService](c, explorer.DeleteUploadSessionParameterCtx{})
	err := service.Delete(c)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		c.Abort()
		return
	}

	c.JSON(200, serializer.Response{})
}

// CreateUploadSession 创建上传会话
func CreateUploadSession(c *gin.Context) {
	service := ParametersFromContext[*explorer.CreateUploadSessionService](c, explorer.CreateUploadSessionParameterCtx{})
	resp, err := service.Create(c)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		c.Abort()
		return
	}

	c.JSON(200, serializer.Response{
		Data: resp,
	})
}

// CreateFile 创建空白文件
func CreateFile(c *gin.Context) {
	service := ParametersFromContext[*explorer.CreateFileService](c, explorer.CreateFileParameterCtx{})
	resp, err := service.Create(c)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		c.Abort()
		return
	}

	opts := []audit.Option{
		audit.WithContent(&types.AuditLogContent{
			Category:     int(types.AuditLogFileCreate),
			OriginalName: resp.Name,
			From:         service.Uri,
		}),
	}
	if fid, err := dependency.FromContext(c).HashIDEncoder().Decode(resp.ID, hashid.FileID); err == nil && fid > 0 {
		opts = append(opts, audit.WithFileID(fid))
	}
	dependency.FromContext(c).AuditRecorder().RecordEvent(c, types.AuditLogFileCreate, opts...)
	c.JSON(200, serializer.Response{
		Data: resp,
	})
}

// RenameFile Renames a file.
func RenameFile(c *gin.Context) {
	service := ParametersFromContext[*explorer.RenameFileService](c, explorer.RenameFileParameterCtx{})
	resp, err := service.Rename(c)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		c.Abort()
		return
	}

	opts := []audit.Option{
		audit.WithContent(&types.AuditLogContent{
			Category: int(types.AuditLogFileRename),
			From:     service.Uri,
			NewName:  service.NewName,
		}),
	}
	if fid, err := dependency.FromContext(c).HashIDEncoder().Decode(resp.ID, hashid.FileID); err == nil && fid > 0 {
		opts = append(opts, audit.WithFileID(fid))
	}
	dependency.FromContext(c).AuditRecorder().RecordEvent(c, types.AuditLogFileRename, opts...)
	c.JSON(200, serializer.Response{
		Data: resp,
	})
}

// MoveFile Moves or Copy files.
func MoveFile(c *gin.Context) {
	service := ParametersFromContext[*explorer.MoveFileService](c, explorer.MoveFileParameterCtx{})
	fileIDs := make([]int, len(service.Uris))
	for i, uriStr := range service.Uris {
		fileIDs[i] = resolveFileID(c, uriStr)
	}
	if err := service.Move(c); err != nil {
		c.JSON(200, serializer.Err(c, err))
		c.Abort()
		return
	}

	ev := types.AuditLogMoveTo
	if service.Copy {
		ev = types.AuditLogCopyTo
	}
	if len(service.Uris) > 0 {
		for i, uriStr := range service.Uris {
			content := &types.AuditLogContent{
				Category: int(ev),
				From:     uriStr,
				To:       service.Dst,
			}
			recordFileIDEvent(c, ev, fileIDs[i], content)
		}
	} else {
		recordFileIDEvent(c, ev, 0, &types.AuditLogContent{Category: int(ev), To: service.Dst})
	}
	c.JSON(200, serializer.Response{})
}

// Delete 删除文件或目录
func Delete(c *gin.Context) {
	service := ParametersFromContext[*explorer.DeleteFileService](c, explorer.DeleteFileParameterCtx{})
	fileIDs := make([]int, len(service.Uris))
	for i, uriStr := range service.Uris {
		fileIDs[i] = resolveFileID(c, uriStr)
	}
	err := service.Delete(c)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		c.Abort()
		return
	}

	ev := types.AuditLogMoveToTrash
	if service.SkipSoftDelete {
		ev = types.AuditLogDeleteFile
	}
	if len(service.Uris) > 0 {
		for i, uriStr := range service.Uris {
			content := &types.AuditLogContent{
				Category: int(ev),
				From:     uriStr,
			}
			recordFileIDEvent(c, ev, fileIDs[i], content)
		}
	} else {
		recordFileIDEvent(c, ev, 0, &types.AuditLogContent{Category: int(ev)})
	}
	c.JSON(200, serializer.Response{})
}

// Restore restore file or directory
func Restore(c *gin.Context) {
	service := ParametersFromContext[*explorer.DeleteFileService](c, explorer.DeleteFileParameterCtx{})
	err := service.Restore(c)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		c.Abort()
		return
	}

	c.JSON(200, serializer.Response{})
}

// EmptyTrash hard-deletes every top-level item in the current user's trash bin.
func EmptyTrash(c *gin.Context) {
	err := explorer.EmptyTrash(c)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		c.Abort()
		return
	}

	c.JSON(200, serializer.Response{})
}

// Unlock unlocks files by given tokens
func Unlock(c *gin.Context) {
	service := ParametersFromContext[*explorer.UnlockFileService](c, explorer.UnlockFileParameterCtx{})
	err := service.Unlock(c)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		c.Abort()
		return
	}

	c.JSON(200, serializer.Response{})
}

// Pin pins files by given uri
func Pin(c *gin.Context) {
	service := ParametersFromContext[*explorer.PinFileService](c, explorer.PinFileParameterCtx{})
	err := service.PinFile(c)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		return
	}

	c.JSON(200, serializer.Response{})
}

// Unpin unpins files by given uri
func Unpin(c *gin.Context) {
	service := ParametersFromContext[*explorer.PinFileService](c, explorer.PinFileParameterCtx{})
	err := service.UnpinFile(c)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		return
	}

	c.JSON(200, serializer.Response{})
}

// PatchMetadata patch metadata
func PatchMetadata(c *gin.Context) {
	service := ParametersFromContext[*explorer.PatchMetadataService](c, explorer.PatchMetadataParameterCtx{})
	err := service.Patch(c)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		c.Abort()
		return
	}

	for _, uriStr := range service.Uris {
		recordFileEvent(c, types.AuditLogUpdateMetadata, uriStr, &types.AuditLogContent{From: uriStr})
	}
	c.JSON(200, serializer.Response{})
}

// GetFileInfo gets file info
func GetFileInfo(c *gin.Context) {
	service := ParametersFromContext[*explorer.GetFileInfoService](c, explorer.GetFileInfoParameterCtx{})
	resp, err := service.Get(c)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		c.Abort()
		return
	}

	c.JSON(200, serializer.Response{
		Data: resp,
	})
}

// SetCurrentVersion sets current version
func SetCurrentVersion(c *gin.Context) {
	service := ParametersFromContext[*explorer.SetCurrentVersionService](c, explorer.SetCurrentVersionParamCtx{})
	err := service.Set(c)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		c.Abort()
		return
	}

	recordFileEvent(c, types.AuditLogSetCurrentVersion, service.Uri, &types.AuditLogContent{
		From: service.Uri,
		Exts: map[string]string{"version": service.Version},
	})
	c.JSON(200, serializer.Response{})
}

// DeleteVersion deletes a version
func DeleteVersion(c *gin.Context) {
	service := ParametersFromContext[*explorer.DeleteVersionService](c, explorer.DeleteVersionParamCtx{})
	fid := resolveFileID(c, service.Uri)
	err := service.Delete(c)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		c.Abort()
		return
	}

	recordFileIDEvent(c, types.AuditLogDeleteVersion, fid, &types.AuditLogContent{
		From: service.Uri,
	})
	c.JSON(200, serializer.Response{})
}

func GetFileActivities(c *gin.Context) {
	service := ParametersFromContext[*explorer.FileActivitiesService](c, explorer.FileActivitiesParamCtx{})
	res, err := service.List(c)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		return
	}
	c.JSON(200, serializer.Response{Data: res})
}

func PatchView(c *gin.Context) {
	service := ParametersFromContext[*explorer.PatchViewService](c, explorer.PatchViewParameterCtx{})
	err := service.Patch(c)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		c.Abort()
		return
	}

	recordFileEvent(c, types.AuditLogUpdateView, service.Uri, &types.AuditLogContent{From: service.Uri})
	c.JSON(200, serializer.Response{})
}

func ListArchiveFiles(c *gin.Context) {
	service := ParametersFromContext[*explorer.ArchiveListFilesService](c, explorer.ArchiveListFilesParamCtx{})
	resp, err := service.List(c)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		c.Abort()
		return
	}

	c.JSON(200, serializer.Response{
		Data: resp,
	})
}

func HandleExplorerEventsPush(c *gin.Context) {
	service := ParametersFromContext[*explorer.ExplorerEventService](c, explorer.ExplorerEventParamCtx{})
	err := service.HandleExplorerEventsPush(c)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		c.Abort()
		return
	}
}

func FulltextSearch(c *gin.Context) {
	service := ParametersFromContext[*explorer.FulltextSearchService](c, explorer.FulltextSearchParamCtx{})
	resp, err := service.Search(c)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		c.Abort()
		return
	}

	c.JSON(200, serializer.Response{
		Data: resp,
	})
}

// MountStoragePolicy mounts storage policy to folder
func MountStoragePolicy(c *gin.Context) {
	service := ParametersFromContext[*explorer.MountPolicyService](c, explorer.MountPolicyParamCtx{})
	res, err := service.Mount(c)
	if err != nil {
		c.JSON(200, serializer.Err(c, err))
		c.Abort()
		return
	}

	recordFileEvent(c, types.AuditLogMount, service.Uri, &types.AuditLogContent{
		From:            service.Uri,
		StoragePolicyID: service.PolicyID,
	})
	c.JSON(200, serializer.Response{Data: res})
}

// SetFilePermission sets permission for files
func SetFilePermission(c *gin.Context) {
	service := ParametersFromContext[*explorer.SetPermissionService](c, explorer.SetPermissionParamCtx{})
	if err := service.Set(c); err != nil {
		c.JSON(200, serializer.Err(c, err))
		c.Abort()
		return
	}

	for _, uriStr := range service.Uris {
		recordFileEvent(c, types.AuditLogSetFilePermission, uriStr, &types.AuditLogContent{From: uriStr})
	}
	c.JSON(200, serializer.Response{})
}

// ClearFilePermission clears permission for files
func ClearFilePermission(c *gin.Context) {
	service := ParametersFromContext[*explorer.ClearPermissionService](c, explorer.ClearPermissionParamCtx{})
	if err := service.Clear(c); err != nil {
		c.JSON(200, serializer.Err(c, err))
		c.Abort()
		return
	}

	for _, uriStr := range service.Uris {
		recordFileEvent(c, types.AuditLogSetFilePermission, uriStr, &types.AuditLogContent{From: uriStr})
	}
	c.JSON(200, serializer.Response{})
}


