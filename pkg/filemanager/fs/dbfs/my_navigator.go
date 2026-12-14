package dbfs

import (
	"context"
	"fmt"
	"github.com/cloudreve/Cloudreve/v4/inventory/types"

	"github.com/cloudreve/Cloudreve/v4/ent"
	"github.com/cloudreve/Cloudreve/v4/ent/user"
	"github.com/cloudreve/Cloudreve/v4/inventory"
	"github.com/cloudreve/Cloudreve/v4/pkg/boolset"
	"github.com/cloudreve/Cloudreve/v4/pkg/cache"
	"github.com/cloudreve/Cloudreve/v4/pkg/filemanager/fs"
	"github.com/cloudreve/Cloudreve/v4/pkg/hashid"
	"github.com/cloudreve/Cloudreve/v4/pkg/logging"
	"github.com/cloudreve/Cloudreve/v4/pkg/setting"
)

var myNavigatorCapability = &boolset.BooleanSet{}

// NewAdminMyNavigator creates an administrator navigator for accessing any user's
// "my" file system with full privileges via the "@admin" file system scheme.
func NewAdminMyNavigator(u *ent.User, fileClient inventory.FileClient, userClient inventory.UserClient, l logging.Logger,
	config *setting.DBFS, hasher hashid.Encoder) Navigator {
	n := NewMyNavigator(u, fileClient, userClient, l, config, hasher).(*myNavigator)
	n.adminMode = true
	return n
}

func isAdminNavigator(n Navigator) bool {
	mn, ok := n.(*myNavigator)
	return ok && mn.adminMode
}

// NewMyNavigator creates a navigator for user's "my" file system.
func NewMyNavigator(u *ent.User, fileClient inventory.FileClient, userClient inventory.UserClient, l logging.Logger,
	config *setting.DBFS, hasher hashid.Encoder) Navigator {
	n := &myNavigator{
		user:       u,
		l:          l,
		fileClient: fileClient,
		userClient: userClient,
		config:     config,
	}
	n.baseNavigator = newBaseNavigator(fileClient, n.filterChild, u, hasher, config)
	return n
}

type myNavigator struct {
	l          logging.Logger
	user       *ent.User
	fileClient inventory.FileClient
	userClient inventory.UserClient

	config *setting.DBFS
	*baseNavigator
	root           *File
	disableRecycle bool
	persist        func()
	// adminMode is true when an administrator accesses a user's files via "@admin".
	adminMode bool
	// crossUserACL is true when accessing another user's files via "@my" with File.Props.Permissions.
	crossUserACL    bool
	evaluatedPerm   string
	evaluatedPermBs *boolset.BooleanSet
}

func (n *myNavigator) capability() *boolset.BooleanSet {
	if n.adminMode {
		return myNavigatorCapability
	}
	if n.crossUserACL {
		if n.evaluatedPerm == "" {
			return myNavigatorCapability
		}
		return capabilitiesFromFilePerm(n.evaluatedPerm, true)
	}
	return myNavigatorCapability
}

func (n *myNavigator) IsACLControlled() bool {
	return n.crossUserACL
}

func (n *myNavigator) HasPermission(perm types.FilePermission) bool {
	if !n.crossUserACL {
		return true
	}
	if n.evaluatedPermBs == nil {
		if n.evaluatedPerm == "" {
			return false
		}
		bs, err := boolset.FromString(n.evaluatedPerm)
		if err != nil {
			return false
		}
		n.evaluatedPermBs = bs
	}
	return n.evaluatedPermBs.Enabled(int(perm))
}

func (n *myNavigator) filterChild(_ context.Context, f *File) (*File, bool) {
	if !n.crossUserACL || f == nil {
		return f, true
	}

	perm := n.evaluatedPerm
	if f.Parent != nil && f.Parent.PermissionStr != "" {
		perm = f.Parent.PermissionStr
	}
	if f.Model != nil && f.Model.Props != nil && f.Model.Props.Permissions != nil {
		perm = EvaluateFilePermission(f.Model.Props.Permissions, n.user, n.root.OwnerModel, n.hasher)
		if !hasAnyFilePerm(perm, types.FilePermissionRead, types.FilePermissionList) {
			return nil, false
		}
	}

	f.PermissionStr = perm
	f.CapabilitiesBs = capabilitiesFromFilePerm(perm, true)
	return f, true
}

func (n *myNavigator) Recycle() {
	if n.persist != nil {
		n.persist()
		n.persist = nil
	}
	if n.root != nil && !n.disableRecycle {
		n.root.Recycle()
	}
}

func (n *myNavigator) PersistState(kv cache.Driver, key string) {
	n.disableRecycle = true
	n.persist = func() {
		kv.Set(key, n.root, ContextHintTTL)
	}
}

func (n *myNavigator) RestoreState(s State) error {
	n.disableRecycle = true
	if state, ok := s.(*File); ok {
		isAdmin := n.user.Edges.Group != nil && n.user.Edges.Group.Permissions.Enabled(int(types.GroupPermissionIsAdmin))
		if n.adminMode {
			if !isAdmin {
				return ErrPermissionDenied
			}
			n.crossUserACL = false
		} else if state.OwnerModel != nil && state.OwnerModel.ID != n.user.ID {
			n.crossUserACL = true
		}
		n.root = state
		n.evaluatedPerm = ""
		n.evaluatedPermBs = nil
		return nil
	}

	return fmt.Errorf("invalid state type: %T", s)
}

func (n *myNavigator) To(ctx context.Context, path *fs.URI) (*File, error) {
	isAdmin := n.user.Edges.Group != nil && n.user.Edges.Group.Permissions.Enabled(int(types.GroupPermissionIsAdmin))
	if n.adminMode && !isAdmin {
		return nil, ErrPermissionDenied
	}

	if n.root == nil {
		// Anonymous user does not have a root folder.
		if inventory.IsAnonymousUser(n.user) {
			return nil, ErrLoginRequired
		}

		fsUid, err := n.hasher.Decode(path.ID(hashid.EncodeUserID(n.hasher, n.user.ID)), hashid.UserID)
		if err != nil {
			return nil, fs.ErrPathNotExist.WithError(fmt.Errorf("invalid user id"))
		}
		if n.adminMode {
			n.crossUserACL = false
		} else if fsUid != n.user.ID {
			// Access to another user's files via "@my" strictly follows explicit File.Props.Permissions.
			n.crossUserACL = true
		}

		ctx = context.WithValue(ctx, inventory.LoadUserGroup{}, true)
		targetUser, err := n.userClient.GetByID(ctx, fsUid)
		if err != nil {
			return nil, fs.ErrPathNotExist.WithError(fmt.Errorf("user not found: %w", err))
		}

		if targetUser.Status != user.StatusActive && !n.adminMode {
			return nil, fs.ErrPathNotExist.WithError(fmt.Errorf("inactive user"))
		}

		rootFile, err := n.fileClient.Root(ctx, targetUser)
		if err != nil {
			n.l.Info("User's root folder not found: %s, will initialize it.", err)
			return nil, ErrFsNotInitialized
		}

		n.root = newFile(nil, rootFile)
		rootPath := path.Root()
		if n.adminMode {
			n.root.Path[pathIndexRoot] = newMyIDUri(hashid.EncodeUserID(n.hasher, targetUser.ID))
			n.root.Path[pathIndexUser] = rootPath
		} else {
			n.root.Path[pathIndexRoot], n.root.Path[pathIndexUser] = rootPath, rootPath
		}
		n.root.OwnerModel = targetUser
		n.root.disableView = fsUid != n.user.ID
		n.root.IsUserRoot = true
		n.root.CapabilitiesBs = n.Capabilities(false).Capability
	}

	current, lastAncestor := n.root, n.root
	elements := path.Elements()
	var walkErr error
	var failedElement string
	for index, element := range elements {
		lastAncestor = current
		current, walkErr = n.walkNext(ctx, current, element, index == len(elements)-1)
		if walkErr != nil {
			failedElement = element
			break
		}
	}

	if n.crossUserACL {
		checkNode := current
		if walkErr != nil {
			checkNode = lastAncestor
		}

		var effectiveSetting *types.PermissionSettingReq
		for cur := checkNode; cur != nil; cur = cur.Parent {
			if cur.Model != nil && cur.Model.Props != nil && cur.Model.Props.Permissions != nil {
				effectiveSetting = cur.Model.Props.Permissions
				break
			}
		}
		if effectiveSetting == nil {
			return nil, ErrPermissionDenied
		}

		permStr := EvaluateFilePermission(effectiveSetting, n.user, n.root.OwnerModel, n.hasher)
		if !hasAnyFilePerm(permStr,
			types.FilePermissionRead,
			types.FilePermissionList,
			types.FilePermissionUpdate,
			types.FilePermissionCreate,
			types.FilePermissionDelete,
			types.FilePermissionShare,
		) {
			return nil, ErrPermissionDenied
		}

		bs, err := boolset.FromString(permStr)
		if err != nil {
			return nil, ErrPermissionDenied
		}
		n.evaluatedPerm = permStr
		n.evaluatedPermBs = bs
		checkNode.PermissionStr = permStr
		checkNode.CapabilitiesBs = n.Capabilities(false).Capability
	}

	if walkErr != nil {
		return lastAncestor, fmt.Errorf("failed to walk into %q: %w", failedElement, walkErr)
	}

	return current, nil
}

func (n *myNavigator) Children(ctx context.Context, parent *File, args *ListArgs) (*ListResult, error) {
	return n.baseNavigator.children(ctx, parent, args)
}

func (n *myNavigator) walkNext(ctx context.Context, root *File, next string, isLeaf bool) (*File, error) {
	return n.baseNavigator.walkNext(ctx, root, next, isLeaf)
}

func (n *myNavigator) Capabilities(isSearching bool) *fs.NavigatorProps {
	res := &fs.NavigatorProps{
		Capability:            n.capability(),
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

func (n *myNavigator) Walk(ctx context.Context, levelFiles []*File, limit, depth int, f WalkFunc) error {
	return n.baseNavigator.walk(ctx, levelFiles, limit, depth, f)
}

func (n *myNavigator) FollowTx(ctx context.Context) (func(), error) {
	if _, ok := ctx.Value(inventory.TxCtx{}).(*inventory.Tx); !ok {
		return nil, fmt.Errorf("navigator: no inherited transaction found in context")
	}
	newFileClient, _, _, err := inventory.WithTx(ctx, n.fileClient)
	if err != nil {
		return nil, err
	}

	newUserClient, _, _, err := inventory.WithTx(ctx, n.userClient)

	oldFileClient, oldUserClient := n.fileClient, n.userClient
	revert := func() {
		n.fileClient = oldFileClient
		n.userClient = oldUserClient
		n.baseNavigator.fileClient = oldFileClient
	}

	n.fileClient = newFileClient
	n.userClient = newUserClient
	n.baseNavigator.fileClient = newFileClient
	return revert, nil
}

func (n *myNavigator) ExecuteHook(ctx context.Context, hookType fs.HookType, file *File) error {
	return nil
}

func (n *myNavigator) GetView(ctx context.Context, file *File) *types.ExplorerView {
	return file.View()
}
