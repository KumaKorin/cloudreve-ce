package dbfs

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/cloudreve/Cloudreve/v4/application/constants"
	"github.com/cloudreve/Cloudreve/v4/ent"
	entfile "github.com/cloudreve/Cloudreve/v4/ent/file"
	"github.com/cloudreve/Cloudreve/v4/ent/user"
	"github.com/cloudreve/Cloudreve/v4/inventory"
	"github.com/cloudreve/Cloudreve/v4/inventory/types"
	"github.com/cloudreve/Cloudreve/v4/pkg/boolset"
	"github.com/cloudreve/Cloudreve/v4/pkg/cache"
	"github.com/cloudreve/Cloudreve/v4/pkg/filemanager/fs"
	"github.com/cloudreve/Cloudreve/v4/pkg/hashid"
	"github.com/cloudreve/Cloudreve/v4/pkg/logging"
	"github.com/cloudreve/Cloudreve/v4/pkg/setting"
)

var sharedWithMeNavigatorCapability = &boolset.BooleanSet{}

// NewSharedWithMeNavigator creates a navigator for user's "shared with me" file system.
func NewSharedWithMeNavigator(u *ent.User, fileClient inventory.FileClient, shareClient inventory.ShareClient,
	settingClient setting.Provider, l logging.Logger, config *setting.DBFS, hasher hashid.Encoder) Navigator {
	n := &sharedWithMeNavigator{
		user:          u,
		l:             l,
		fileClient:    fileClient,
		shareClient:   shareClient,
		settingClient: settingClient,
		config:        config,
		hasher:        hasher,
	}
	n.baseNavigator = newBaseNavigator(fileClient, defaultFilter, u, hasher, config)
	return n
}

type sharedWithMeNavigator struct {
	l             logging.Logger
	user          *ent.User
	fileClient    inventory.FileClient
	shareClient   inventory.ShareClient
	settingClient setting.Provider
	config        *setting.DBFS
	hasher        hashid.Encoder

	root *File
	*baseNavigator
}

func (t *sharedWithMeNavigator) Recycle() {

}

func (n *sharedWithMeNavigator) PersistState(kv cache.Driver, key string) {
}

func (n *sharedWithMeNavigator) RestoreState(s State) error {
	return nil
}

func (t *sharedWithMeNavigator) To(ctx context.Context, path *fs.URI) (*File, error) {
	// Anonymous user does not have a trash folder.
	if inventory.IsAnonymousUser(t.user) {
		return nil, ErrLoginRequired
	}

	elements := path.Elements()
	if len(elements) > 0 {
		// Shared with me folder is a flatten tree, only root can be accessed.
		return nil, fs.ErrPathNotExist.WithError(fmt.Errorf("invalid Path %q", path))
	}

	if t.root == nil {
		rootFile, err := t.fileClient.Root(ctx, t.user)
		if err != nil {
			t.l.Info("User's root folder not found: %s, will initialize it.", err)
			return nil, ErrFsNotInitialized
		}

		t.root = newFile(nil, rootFile)
		rootPath := newSharedWithMeUri("")
		t.root.Path[pathIndexRoot], t.root.Path[pathIndexUser] = rootPath, rootPath
		t.root.OwnerModel = t.user
		t.root.IsUserRoot = true
		t.root.CapabilitiesBs = t.Capabilities(false).Capability
	}

	return t.root, nil
}

func (t *sharedWithMeNavigator) Children(ctx context.Context, parent *File, args *ListArgs) (*ListResult, error) {
	if t.settingClient != nil && t.settingClient.SharedWithMeMode(ctx) == setting.SharedWithMeModeACL && t.fileClient != nil {
		return t.childrenACL(ctx, args)
	}

	args.SharedWithMe = true
	res, err := t.baseNavigator.children(ctx, nil, args)
	if err != nil {
		return nil, err
	}

	// Adding user uri for each file.
	for i := 0; i < len(res.Files); i++ {
		res.Files[i].Path[pathIndexUser] = newSharedWithMeUri(hashid.EncodeFileID(t.hasher, res.Files[i].Model.ID))
	}

	return res, nil
}

func (t *sharedWithMeNavigator) Capabilities(isSearching bool) *fs.NavigatorProps {
	res := &fs.NavigatorProps{
		Capability:            sharedWithMeNavigatorCapability,
		OrderDirectionOptions: fullOrderDirectionOption,
		OrderByOptions:        fullOrderByOption,
		MaxPageSize:           t.config.MaxPageSize,
	}

	if isSearching {
		res.OrderByOptions = searchLimitedOrderByOption
	}

	return res
}

func (t *sharedWithMeNavigator) Walk(ctx context.Context, levelFiles []*File, limit, depth int, f WalkFunc) error {
	return errors.New("not implemented")
}

func (n *sharedWithMeNavigator) FollowTx(ctx context.Context) (func(), error) {
	if _, ok := ctx.Value(inventory.TxCtx{}).(*inventory.Tx); !ok {
		return nil, fmt.Errorf("navigator: no inherited transaction found in context")
	}
	newFileClient, _, _, err := inventory.WithTx(ctx, n.fileClient)
	if err != nil {
		return nil, err
	}
	var newShareClient inventory.ShareClient
	if n.shareClient != nil {
		newShareClient, _, _, err = inventory.WithTx(ctx, n.shareClient)
		if err != nil {
			return nil, err
		}
	}

	oldFileClient, oldShareClient := n.fileClient, n.shareClient
	revert := func() {
		n.fileClient = oldFileClient
		n.baseNavigator.fileClient = oldFileClient
		n.shareClient = oldShareClient
	}

	n.fileClient = newFileClient
	n.baseNavigator.fileClient = newFileClient
	if n.shareClient != nil {
		n.shareClient = newShareClient
	}
	return revert, nil
}

func (n *sharedWithMeNavigator) ExecuteHook(ctx context.Context, hookType fs.HookType, file *File) error {
	return nil
}

func (n *sharedWithMeNavigator) GetView(ctx context.Context, file *File) *types.ExplorerView {
	if view, ok := n.user.Settings.FsViewMap[string(constants.FileSystemSharedWithMe)]; ok {
		return &view
	}
	return getDefaultView()
}

func (t *sharedWithMeNavigator) childrenACL(ctx context.Context, args *ListArgs) (*ListResult, error) {
	page := 0
	pageSize := defaultPageSize
	var orderBy string
	var order inventory.OrderDirection
	var search *inventory.SearchFileParameters
	var streamCallback func([]*File)

	if args != nil {
		if args.Page != nil {
			if args.Page.Page > 0 {
				page = args.Page.Page
			}
			if args.Page.PageSize > 0 {
				pageSize = args.Page.PageSize
			}
			orderBy = args.Page.OrderBy
			order = args.Page.Order
		}
		search = args.Search
		streamCallback = args.StreamCallback
	}

	if inventory.IsAnonymousUser(t.user) {
		return &ListResult{
			Files: []*File{},
			Pagination: &inventory.PaginationResults{
				Page:       page,
				PageSize:   pageSize,
				TotalItems: 0,
			},
		}, nil
	}

	files, err := t.fileClient.ListFilesWithPermissions(ctx, t.user.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to list accessible files: %w", err)
	}

	pathCache := make(map[int]ownerPathNode)
	matched := make([]*File, 0, len(files))
	capBs := t.Capabilities(false).Capability

	for _, srcFile := range files {
		if srcFile == nil || srcFile.Props == nil || srcFile.Props.Permissions == nil {
			continue
		}

		owner := srcFile.Edges.Owner
		if owner == nil || owner.ID == t.user.ID || owner.Status != user.StatusActive {
			continue
		}

		if !IsExplicitlyTargeted(srcFile.Props.Permissions, t.user, owner, t.hasher) {
			continue
		}

		permStr := EvaluateFilePermission(srcFile.Props.Permissions, t.user, owner, t.hasher)
		if !hasAnyFilePerm(permStr, types.FilePermissionRead, types.FilePermissionList) {
			continue
		}

		segments, inRoot := t.resolveOwnerRootPath(ctx, srcFile, pathCache)
		if !inRoot || len(segments) == 0 {
			continue
		}

		ownerHashID := hashid.EncodeUserID(t.hasher, owner.ID)
		targetURI := newMyIDUri(ownerHashID).Join(segments...)

		modelCopy := *srcFile
		modelCopy.Edges.Shares = nil

		metaCopy := make([]*ent.Metadata, 0, len(srcFile.Edges.Metadata)+1)
		for _, m := range srcFile.Edges.Metadata {
			if m.Name == MetadataSharedRedirect || m.Name == MetadataSharedOwner || m.Name == MetadataRestoreUri {
				continue
			}
			metaCopy = append(metaCopy, m)
		}
		metaCopy = append(metaCopy,
			&ent.Metadata{Name: MetadataSharedOwner, Value: ownerHashID, IsPublic: true},
		)
		modelCopy.Edges.Metadata = metaCopy

		f := newFile(nil, &modelCopy)
		f.OwnerModel = owner
		f.PermissionStr = permStr
		f.Path[pathIndexUser] = targetURI
		f.CapabilitiesBs = capBs

		if search != nil && !matchesSharedWithMeSearch(f, search) {
			continue
		}

		matched = append(matched, f)
	}

	sortSharedWithMeFiles(matched, orderBy, order)

	total := len(matched)
	start := page * pageSize
	if start > total {
		start = total
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	paged := matched[start:end]

	if streamCallback != nil && len(paged) > 0 {
		streamCallback(paged)
	}

	return &ListResult{
		Files: paged,
		Pagination: &inventory.PaginationResults{
			Page:       page,
			PageSize:   pageSize,
			TotalItems: total,
			IsCursor:   false,
		},
	}, nil
}

type ownerPathNode struct {
	segments []string
	inRoot   bool
}

func (t *sharedWithMeNavigator) resolveOwnerRootPath(ctx context.Context, f *ent.File, cache map[int]ownerPathNode) ([]string, bool) {
	if f == nil || f.FileChildren == 0 {
		return nil, false
	}

	chain := make([]*ent.File, 0, 8)
	cur := f
	var base ownerPathNode

	for cur != nil {
		if cached, ok := cache[cur.ID]; ok {
			base = cached
			break
		}
		if cur.FileChildren == 0 {
			base = ownerPathNode{
				segments: nil,
				inRoot:   cur.Name == inventory.RootFolderName,
			}
			cache[cur.ID] = base
			break
		}
		chain = append(chain, cur)
		parent, err := t.fileClient.GetParentFile(ctx, cur, false)
		if err != nil {
			base = ownerPathNode{inRoot: false}
			break
		}
		cur = parent
	}

	if !base.inRoot {
		for _, node := range chain {
			cache[node.ID] = ownerPathNode{inRoot: false}
		}
		return nil, false
	}

	segments := append([]string(nil), base.segments...)
	for i := len(chain) - 1; i >= 0; i-- {
		node := chain[i]
		segments = append(segments, node.Name)
		cache[node.ID] = ownerPathNode{
			segments: append([]string(nil), segments...),
			inRoot:   true,
		}
	}
	return segments, true
}

func matchesSharedWithMeSearch(f *File, s *inventory.SearchFileParameters) bool {
	if s == nil {
		return true
	}

	if s.Type != nil && f.Type() != *s.Type {
		return false
	}

	if len(s.Name) > 0 {
		name := f.DisplayName()
		lowerName := strings.ToLower(name)
		matchedAny := false
		matchedAll := true
		for _, rawTerm := range s.Name {
			term := strings.Trim(rawTerm, "\"")
			var ok bool
			if s.CaseFolding {
				ok = strings.Contains(lowerName, strings.ToLower(term))
			} else {
				ok = strings.Contains(name, term)
			}
			if ok {
				matchedAny = true
			} else {
				matchedAll = false
			}
		}
		if s.NameOperatorOr && !matchedAny {
			return false
		}
		if !s.NameOperatorOr && !matchedAll {
			return false
		}
	}

	if (s.SizeLte > 0 || s.SizeGte > 0) && (f.Size() < s.SizeGte || (s.SizeLte > 0 && f.Size() > s.SizeLte)) {
		return false
	}

	if s.CreatedAtGte != nil && f.CreatedAt().Before(*s.CreatedAtGte) {
		return false
	}
	if s.CreatedAtLte != nil && f.CreatedAt().After(*s.CreatedAtLte) {
		return false
	}
	if s.UpdatedAtGte != nil && f.UpdatedAt().Before(*s.UpdatedAtGte) {
		return false
	}
	if s.UpdatedAtLte != nil && f.UpdatedAt().After(*s.UpdatedAtLte) {
		return false
	}

	return true
}

func sortSharedWithMeFiles(files []*File, orderBy string, order inventory.OrderDirection) {
	desc := order == inventory.OrderDirectionDesc
	sort.SliceStable(files, func(i, j int) bool {
		a, b := files[i], files[j]
		aFolder := a.Type() == types.FileTypeFolder
		bFolder := b.Type() == types.FileTypeFolder
		if aFolder != bFolder {
			return aFolder
		}

		var cmp int
		switch orderBy {
		case entfile.FieldName:
			cmp = strings.Compare(strings.ToLower(a.DisplayName()), strings.ToLower(b.DisplayName()))
		case entfile.FieldSize:
			switch {
			case a.Size() < b.Size():
				cmp = -1
			case a.Size() > b.Size():
				cmp = 1
			}
		case entfile.FieldCreatedAt:
			if a.CreatedAt().Before(b.CreatedAt()) {
				cmp = -1
			} else if a.CreatedAt().After(b.CreatedAt()) {
				cmp = 1
			}
		case entfile.FieldUpdatedAt:
			if a.UpdatedAt().Before(b.UpdatedAt()) {
				cmp = -1
			} else if a.UpdatedAt().After(b.UpdatedAt()) {
				cmp = 1
			}
		default:
			return false
		}

		if cmp == 0 {
			return false
		}
		if desc {
			return cmp > 0
		}
		return cmp < 0
	})
}
