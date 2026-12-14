package dbfs

import (
	"context"
	"fmt"

	"github.com/cloudreve/Cloudreve/v4/application/constants"
	"github.com/cloudreve/Cloudreve/v4/ent"
	"github.com/cloudreve/Cloudreve/v4/inventory"
	"github.com/cloudreve/Cloudreve/v4/inventory/types"
	"github.com/cloudreve/Cloudreve/v4/pkg/boolset"
	"github.com/cloudreve/Cloudreve/v4/pkg/cache"
	"github.com/cloudreve/Cloudreve/v4/pkg/filemanager/fs"
	"github.com/cloudreve/Cloudreve/v4/pkg/hashid"
	"github.com/cloudreve/Cloudreve/v4/pkg/logging"
	"github.com/cloudreve/Cloudreve/v4/pkg/serializer"
	"github.com/cloudreve/Cloudreve/v4/pkg/setting"
)

var (
	ErrShareNotFound = serializer.NewError(serializer.CodeNotFound, "Shared file does not exist", nil)
	ErrNotPurchased  = serializer.NewError(serializer.CodePurchaseRequired, "You need to purchased this share", nil)
)

const (
	PurchaseTicketHeader = constants.CrHeaderPrefix + "Purchase-Ticket"
)

var shareNavigatorCapability = &boolset.BooleanSet{}

// NewShareNavigator creates a navigator for user's "shared" file system.
func NewShareNavigator(u *ent.User, fileClient inventory.FileClient, shareClient inventory.ShareClient,
	l logging.Logger, config *setting.DBFS, hasher hashid.Encoder) Navigator {
	n := &shareNavigator{
		user:        u,
		l:           l,
		fileClient:  fileClient,
		shareClient: shareClient,
		config:      config,
	}
	n.baseNavigator = newBaseNavigator(fileClient, defaultFilter, u, hasher, config)
	return n
}

type (
	shareNavigator struct {
		l           logging.Logger
		user        *ent.User
		fileClient  inventory.FileClient
		shareClient inventory.ShareClient
		config      *setting.DBFS

		*baseNavigator
		shareRoot       *File
		singleFileShare bool
		ownerRoot       *File
		share           *ent.Share
		owner           *ent.User
		evaluatedPerm   string
		evaluatedPermBs *boolset.BooleanSet // cached parsed boolset; invalidated on RestoreState
		disableRecycle  bool
		persist         func()
	}

	shareNavigatorState struct {
		ShareRoot       *File
		OwnerRoot       *File
		SingleFileShare bool
		Share           *ent.Share
		Owner           *ent.User
		EvaluatedPerm   string
	}
)

func (n *shareNavigator) PersistState(kv cache.Driver, key string) {
	n.disableRecycle = true
	n.persist = func() {
		kv.Set(key, shareNavigatorState{
			ShareRoot:       n.shareRoot,
			OwnerRoot:       n.ownerRoot,
			SingleFileShare: n.singleFileShare,
			Share:           n.share,
			Owner:           n.owner,
			EvaluatedPerm:   n.evaluatedPerm,
		}, ContextHintTTL)
	}
}

func (n *shareNavigator) RestoreState(s State) error {
	n.disableRecycle = true
	if state, ok := s.(shareNavigatorState); ok {
		n.shareRoot = state.ShareRoot
		n.ownerRoot = state.OwnerRoot
		n.singleFileShare = state.SingleFileShare
		n.share = state.Share
		n.owner = state.Owner
		n.evaluatedPerm = state.EvaluatedPerm
		n.evaluatedPermBs = nil // invalidate cache when restoring state
		return nil
	}

	return fmt.Errorf("invalid state type: %T", s)
}

func (n *shareNavigator) Recycle() {
	if n.persist != nil {
		n.persist()
		n.persist = nil
	}

	if !n.disableRecycle {
		if n.ownerRoot != nil {
			n.ownerRoot.Recycle()
		} else if n.shareRoot != nil {
			n.shareRoot.Recycle()
		}
	}
}

func (n *shareNavigator) Root(ctx context.Context, path *fs.URI) (*File, error) {
	ctx = context.WithValue(ctx, inventory.LoadShareUser{}, true)
	ctx = context.WithValue(ctx, inventory.LoadUserGroup{}, true)
	ctx = context.WithValue(ctx, inventory.LoadShareFile{}, true)
	share, err := n.shareClient.GetByHashID(ctx, path.ID(hashid.EncodeUserID(n.hasher, n.user.ID)))
	if err != nil {
		return nil, ErrShareNotFound.WithError(err)
	}

	if err := inventory.IsValidShare(share); err != nil {
		return nil, ErrShareNotFound.WithError(err)
	}

	n.owner = share.Edges.User

	// Check password
	if share.Password != "" && share.Password != path.Password() {
		return nil, ErrShareIncorrectPassword
	}

	// Share permission setting should overwrite root folder's permission
	n.shareRoot = newFile(nil, share.Edges.File)

	// Find the user side root of the file.
	ownerRoot, err := n.findRoot(ctx, n.shareRoot)
	if err != nil {
		return nil, err
	}

	if n.shareRoot.Type() == types.FileTypeFile {
		n.singleFileShare = true
		n.shareRoot = n.shareRoot.Parent
	}

	n.shareRoot.Path[pathIndexUser] = path.Root()
	n.shareRoot.OwnerModel = n.owner
	n.shareRoot.IsUserRoot = true
	n.shareRoot.disableView = (share.Props == nil || !share.Props.ShareView) && n.user.ID != n.owner.ID

	// Check if any ancestors is deleted
	if ownerRoot.Name() != inventory.RootFolderName {
		return nil, ErrShareNotFound
	}

	if n.user.ID != n.owner.ID && !n.user.Edges.Group.Permissions.Enabled(int(types.GroupPermissionShareDownload)) {
		if inventory.IsAnonymousUser(n.user) {
			return nil, serializer.NewError(
				serializer.CodeAnonymouseAccessDenied,
				fmt.Sprintf("You don't have permission to access share links"),
				err,
			)
		}

		return nil, serializer.NewError(
			serializer.CodeNoPermissionErr,
			fmt.Sprintf("You don't have permission to access share links"),
			err,
		)
	}

	n.ownerRoot = ownerRoot
	n.ownerRoot.Path[pathIndexRoot] = newMyIDUri(hashid.EncodeUserID(n.hasher, n.owner.ID))
	n.share = share

	var permSetting *types.PermissionSettingReq
	if share.Props != nil {
		permSetting = share.Props.Permissions
	}
	n.evaluatedPerm = EvaluateSharePermission(permSetting, n.user, n.owner, n.hasher)
	n.shareRoot.PermissionStr = n.evaluatedPerm
	// Capabilities depend on the evaluated permission, so compute them only now.
	n.shareRoot.CapabilitiesBs = n.Capabilities(false).Capability
	return n.shareRoot, nil
}

func (n *shareNavigator) To(ctx context.Context, path *fs.URI) (*File, error) {
	if n.shareRoot == nil {
		root, err := n.Root(ctx, path)
		if err != nil {
			return nil, err
		}

		n.shareRoot = root
	}

	elements := path.Elements()

	if n.singleFileShare {
		if len(elements) == 0 {
			return n.shareRoot, nil
		}

		// The root is the owner's parent folder, not an authorized subtree.
		if len(elements) != 1 {
			return nil, fs.ErrPathNotExist
		}

		file, err := n.latestSharedSingleFile(ctx)
		if err != nil {
			return nil, err
		}

		if file.Name() != elements[0] {
			return nil, fs.ErrPathNotExist
		}

		return file, nil
	}

	current, lastAncestor := n.shareRoot, n.shareRoot
	var err error
	for index, element := range elements {
		lastAncestor = current
		current, err = n.walkNext(ctx, current, element, index == len(elements)-1)
		if err != nil {
			return lastAncestor, fmt.Errorf("failed to walk into %q: %w", element, err)
		}
	}

	return current, nil
}

func (n *shareNavigator) walkNext(ctx context.Context, root *File, next string, isLeaf bool) (*File, error) {
	nextFile, err := n.baseNavigator.walkNext(ctx, root, next, isLeaf)
	if err != nil {
		return nil, err
	}

	if nextFile != nil {
		nextFile.PermissionStr = n.evaluatedPerm
	}

	return nextFile, nil
}

func (n *shareNavigator) Children(ctx context.Context, parent *File, args *ListArgs) (*ListResult, error) {
	if n.singleFileShare {
		file, err := n.latestSharedSingleFile(ctx)
		if err != nil {
			return nil, err
		}

		file.PermissionStr = n.evaluatedPerm
		return &ListResult{
			Files:          []*File{file},
			Pagination:     &inventory.PaginationResults{},
			SingleFileView: true,
		}, nil
	}

	res, err := n.baseNavigator.children(ctx, parent, args)
	if err != nil {
		return nil, err
	}
	for _, f := range res.Files {
		f.PermissionStr = n.evaluatedPerm
	}
	return res, nil
}

func (n *shareNavigator) latestSharedSingleFile(ctx context.Context) (*File, error) {
	if n.singleFileShare {
		file, err := n.fileClient.GetByID(ctx, n.share.Edges.File.ID)
		if err != nil {
			return nil, err
		}

		f := newFile(n.shareRoot, file)
		f.OwnerModel = n.shareRoot.OwnerModel
		f.PermissionStr = n.evaluatedPerm

		return f, nil
	}

	return nil, fs.ErrPathNotExist
}

func (n *shareNavigator) IsACLControlled() bool {
	return true
}

func (n *shareNavigator) HasPermission(perm types.FilePermission) bool {
	if n.evaluatedPerm == "" {
		return false
	}
	// Use cached parsed boolset to avoid repeated string parsing.
	if n.evaluatedPermBs == nil {
		bs, err := boolset.FromString(n.evaluatedPerm)
		if err != nil || bs == nil {
			return false
		}
		n.evaluatedPermBs = bs
	}
	return n.evaluatedPermBs.Enabled(int(perm))
}

func (n *shareNavigator) EvaluatedPerm() string {
	return n.evaluatedPerm
}

func (n *shareNavigator) Capabilities(isSearching bool) *fs.NavigatorProps {
	// Build a dynamic capability set based on evaluated permissions so the
	// frontend receives accurate capability flags per-user instead of the
	// global static set.
	// When evaluatedPerm is empty (navigator not yet initialized / state not
	// yet restored), fall back to the static full set so that getNavigator's
	// capability pre-check still passes.
	cap := &boolset.BooleanSet{}
	if n.evaluatedPerm == "" {
		// Not yet initialised – use the static set for the routing check.
		cap = shareNavigatorCapability
	} else {
		// Capabilities that are always available on a share (read-only baseline)
		boolset.Sets(map[NavigatorCapability]bool{
			NavigatorCapabilityLockFile:    true,
			NavigatorCapabilityInfo:        true,
			NavigatorCapabilityEnterFolder: true,
		}, cap)

		if n.HasPermission(types.FilePermissionList) || n.HasPermission(types.FilePermissionRead) {
			boolset.Set(NavigatorCapabilityListChildren, true, cap)
		}

		if n.HasPermission(types.FilePermissionRead) {
			boolset.Sets(map[NavigatorCapability]bool{
				NavigatorCapabilityDownloadFile:  true,
				NavigatorCapabilityGenerateThumb: true,
			}, cap)
		}

		if n.HasPermission(types.FilePermissionUpdate) {
			boolset.Sets(map[NavigatorCapability]bool{
				NavigatorCapabilityRenameFile:     true,
				NavigatorCapabilityModifyProps:    true,
				NavigatorCapabilityUpdateMetadata: true,
				NavigatorCapabilityVersionControl: true,
			}, cap)
		}

		if n.HasPermission(types.FilePermissionCreate) {
			boolset.Sets(map[NavigatorCapability]bool{
				NavigatorCapabilityCreateFile:  true,
				NavigatorCapabilityUploadFile:  true,
				NavigatorCapabilityMoveToShare: true,
				NavigatorCapabilityCopyToShare: true,
			}, cap)
		}

		if n.HasPermission(types.FilePermissionDelete) {
			boolset.Sets(map[NavigatorCapability]bool{
				NavigatorCapabilityDeleteFile: true,
				NavigatorCapabilitySoftDelete: true,
			}, cap)
		}

		if n.HasPermission(types.FilePermissionShare) {
			boolset.Set(NavigatorCapabilityShare, true, cap)
		}
	}

	res := &fs.NavigatorProps{
		Capability:            cap,
		OrderDirectionOptions: fullOrderDirectionOption,
		OrderByOptions:        fullOrderByOption,
		MaxPageSize:           n.config.MaxPageSize,
	}

	if isSearching {
		res.OrderByOptions = nil
		res.OrderDirectionOptions = nil
	}

	return res
}

func (n *shareNavigator) FollowTx(ctx context.Context) (func(), error) {
	if _, ok := ctx.Value(inventory.TxCtx{}).(*inventory.Tx); !ok {
		return nil, fmt.Errorf("navigator: no inherited transaction found in context")
	}
	newFileClient, _, _, err := inventory.WithTx(ctx, n.fileClient)
	if err != nil {
		return nil, err
	}

	newSharClient, _, _, err := inventory.WithTx(ctx, n.shareClient)

	oldFileClient, oldShareClient := n.fileClient, n.shareClient
	revert := func() {
		n.fileClient = oldFileClient
		n.shareClient = oldShareClient
		n.baseNavigator.fileClient = oldFileClient
	}

	n.fileClient = newFileClient
	n.shareClient = newSharClient
	n.baseNavigator.fileClient = newFileClient
	return revert, nil
}

func (n *shareNavigator) ExecuteHook(ctx context.Context, hookType fs.HookType, file *File) error {
	switch hookType {
	case fs.HookTypeBeforeDownload:
		return n.shareClient.Downloaded(ctx, n.share)
	}
	return nil
}

func (n *shareNavigator) Walk(ctx context.Context, levelFiles []*File, limit, depth int, f WalkFunc) error {
	return n.baseNavigator.walk(ctx, levelFiles, limit, depth, f)
}

func (n *shareNavigator) GetView(ctx context.Context, file *File) *types.ExplorerView {
	return file.View()
}
