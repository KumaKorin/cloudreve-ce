package dbfs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/cloudreve/Cloudreve/v4/application/constants"
	"github.com/cloudreve/Cloudreve/v4/ent"
	_ "github.com/cloudreve/Cloudreve/v4/ent/runtime"
	"github.com/cloudreve/Cloudreve/v4/ent/user"
	"github.com/cloudreve/Cloudreve/v4/inventory"
	"github.com/cloudreve/Cloudreve/v4/inventory/types"
	"github.com/cloudreve/Cloudreve/v4/pkg/boolset"
	"github.com/cloudreve/Cloudreve/v4/pkg/cache"
	"github.com/cloudreve/Cloudreve/v4/pkg/conf"
	"github.com/cloudreve/Cloudreve/v4/pkg/filemanager/eventhub"
	"github.com/cloudreve/Cloudreve/v4/pkg/filemanager/fs"
	"github.com/cloudreve/Cloudreve/v4/pkg/filemanager/lock"
	"github.com/cloudreve/Cloudreve/v4/pkg/hashid"
	"github.com/cloudreve/Cloudreve/v4/pkg/logging"
	"github.com/cloudreve/Cloudreve/v4/pkg/serializer"
	"github.com/cloudreve/Cloudreve/v4/pkg/setting"
	"github.com/stretchr/testify/require"
)

type stubSharedWithMeSettings struct {
	setting.Provider
	mode setting.SharedWithMeMode
}

func (s *stubSharedWithMeSettings) SharedWithMeMode(context.Context) setting.SharedWithMeMode {
	return s.mode
}

func (s *stubSharedWithMeSettings) DBFS(context.Context) *setting.DBFS {
	return &setting.DBFS{MaxPageSize: 100}
}

func (s *stubSharedWithMeSettings) MaxBatchedFile(context.Context) int {
	return 100
}

func (s *stubSharedWithMeSettings) EventHubMaxOfflineDuration(context.Context) time.Duration {
	return time.Hour
}

func (s *stubSharedWithMeSettings) EventHubDebounceDelay(context.Context) time.Duration {
	return time.Hour
}

func permBoolStr(flags ...types.FilePermission) string {
	bs := &boolset.BooleanSet{0}
	for _, f := range flags {
		boolset.Set(f, true, bs)
	}
	s, _ := bs.String()
	return s
}

func setupSharedWithMeFixture(t *testing.T, mode setting.SharedWithMeMode) (
	*ent.Client, inventory.FileClient, inventory.ShareClient, inventory.UserClient, inventory.StoragePolicyClient, hashid.Encoder,
	*ent.Group, *ent.Group, *ent.User, *ent.User, *ent.User,
	*ent.File, *ent.File, *stubSharedWithMeSettings, *ent.StoragePolicy,
) {
	t.Helper()

	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "sharedwithme.db")+"?_fk=1")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	client := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.SQLite, db)))
	t.Cleanup(func() { require.NoError(t, client.Close()) })

	ctx := context.Background()
	require.NoError(t, client.Schema.Create(ctx))

	encoder, err := hashid.New("test-salt")
	require.NoError(t, err)

	policy, err := client.StoragePolicy.Create().
		SetName("local").
		SetType(string(types.PolicyTypeLocal)).
		SetDirNameRule("uploads").
		SetFileNameRule("{originname}").
		SetSettings(&types.PolicySetting{}).
		Save(ctx)
	require.NoError(t, err)

	groupPerms := &boolset.BooleanSet{}
	boolset.Set(types.GroupPermissionShareDownload, true, groupPerms)

	groupA, err := client.Group.Create().SetName("groupA").SetPermissions(groupPerms).SetStoragePoliciesID(policy.ID).Save(ctx)
	require.NoError(t, err)
	groupB, err := client.Group.Create().SetName("groupB").SetPermissions(groupPerms).SetStoragePoliciesID(policy.ID).Save(ctx)
	require.NoError(t, err)

	bob, err := client.User.Create().
		SetEmail("bob@example.com").
		SetNick("bob").
		SetStatus(user.StatusActive).
		SetGroupID(groupA.ID).
		Save(ctx)
	require.NoError(t, err)
	bob.Edges.Group = groupA

	alice, err := client.User.Create().
		SetEmail("alice@example.com").
		SetNick("alice").
		SetStatus(user.StatusActive).
		SetGroupID(groupA.ID).
		Save(ctx)
	require.NoError(t, err)
	alice.Edges.Group = groupA

	charlie, err := client.User.Create().
		SetEmail("charlie@example.com").
		SetNick("charlie").
		SetStatus(user.StatusActive).
		SetGroupID(groupB.ID).
		Save(ctx)
	require.NoError(t, err)
	charlie.Edges.Group = groupB

	bobRoot, err := client.File.Create().
		SetName(inventory.RootFolderName).
		SetOwnerID(bob.ID).
		SetType(int(types.FileTypeFolder)).
		SetStoragePoliciesID(policy.ID).
		Save(ctx)
	require.NoError(t, err)

	bobTrash, err := client.File.Create().
		SetName("trash-root").
		SetOwnerID(bob.ID).
		SetType(int(types.FileTypeFolder)).
		Save(ctx)
	require.NoError(t, err)

	_, err = client.File.Create().
		SetName(inventory.RootFolderName).
		SetOwnerID(alice.ID).
		SetType(int(types.FileTypeFolder)).
		SetStoragePoliciesID(policy.ID).
		Save(ctx)
	require.NoError(t, err)

	_, err = client.File.Create().
		SetName(inventory.RootFolderName).
		SetOwnerID(charlie.ID).
		SetType(int(types.FileTypeFolder)).
		SetStoragePoliciesID(policy.ID).
		Save(ctx)
	require.NoError(t, err)

	memo := cache.NewMemoStore("", logging.NewConsoleLogger(logging.LevelError))
	fileClient := inventory.NewFileClient(client, conf.SQLiteDB, encoder)
	shareClient := inventory.NewShareClient(client, conf.SQLiteDB, encoder)
	userClient := inventory.NewUserClient(client)
	policyClient := inventory.NewStoragePolicyClient(client, memo)
	settings := &stubSharedWithMeSettings{mode: mode}

	return client, fileClient, shareClient, userClient, policyClient, encoder, groupA, groupB, bob, alice, charlie, bobRoot, bobTrash, settings, policy
}

func TestSharedWithMeNavigator_ACLMode(t *testing.T) {
	ctx := context.Background()
	client, fileClient, shareClient, _, _, encoder, _, groupB, bob, alice, charlie, bobRoot, bobTrash, settings, _ :=
		setupSharedWithMeFixture(t, setting.SharedWithMeModeACL)

	noPerm := permBoolStr()
	readListPerm := permBoolStr(types.FilePermissionRead, types.FilePermissionList)
	aliceHashID := hashid.EncodeUserID(encoder, alice.ID)
	bobHashID := hashid.EncodeUserID(encoder, bob.ID)
	groupBHashID := hashid.EncodeGroupID(encoder, groupB.ID)

	createFolder := func(parent *ent.File, name string, perms *types.PermissionSettingReq) *ent.File {
		q := client.File.Create().
			SetName(name).
			SetOwnerID(bob.ID).
			SetParent(parent).
			SetType(int(types.FileTypeFolder))
		if perms != nil {
			q.SetProps(&types.FileProps{Permissions: perms})
		}
		f, err := q.Save(ctx)
		require.NoError(t, err)
		return f
	}
	createFile := func(parent *ent.File, name string, perms *types.PermissionSettingReq) *ent.File {
		q := client.File.Create().
			SetName(name).
			SetOwnerID(bob.ID).
			SetParent(parent).
			SetType(int(types.FileTypeFile)).
			SetSize(128)
		if perms != nil {
			q.SetProps(&types.FileProps{Permissions: perms})
		}
		f, err := q.Save(ctx)
		require.NoError(t, err)
		return f
	}

	explicitFolder := createFolder(bobRoot, "explicitFolder", &types.PermissionSettingReq{
		UserExplicit: map[string]string{aliceHashID: readListPerm},
		Everyone:     noPerm,
		Anonymous:    noPerm,
	})

	createFile(explicitFolder, "explicitFile.txt", &types.PermissionSettingReq{
		UserExplicit: map[string]string{aliceHashID: readListPerm},
		Everyone:     noPerm,
		Anonymous:    noPerm,
	})

	// Explicit user deny must override group allow.
	createFolder(bobRoot, "groupFolder", &types.PermissionSettingReq{
		UserExplicit:  map[string]string{aliceHashID: noPerm},
		GroupExplicit: map[string]string{groupBHashID: readListPerm},
		Everyone:      noPerm,
		Anonymous:     noPerm,
	})

	// Explicit user deny on groupA explicit allow also hides from Alice.
	createFile(bobRoot, "deniedToAlice.txt", &types.PermissionSettingReq{
		UserExplicit: map[string]string{aliceHashID: noPerm},
		SameGroup:    readListPerm,
		Everyone:     noPerm,
		Anonymous:    noPerm,
	})

	createFile(bobRoot, "sameGroupFile.txt", &types.PermissionSettingReq{
		SameGroup: readListPerm,
		Everyone:  noPerm,
		Anonymous: noPerm,
	})

	// Everyone-only file ACL MUST NOT appear in "Shared with me".
	createFile(bobRoot, "everyoneOnly.txt", &types.PermissionSettingReq{
		Everyone:  readListPerm,
		Anonymous: noPerm,
	})

	// Regular Share link (even with Everyone read+list) MUST NOT appear in File-ACL "Shared with me".
	normalShared := createFile(bobRoot, "normalShare.txt", nil)
	_, err := client.Share.Create().
		SetUserID(bob.ID).
		SetFileID(normalShared.ID).
		SetProps(&types.ShareProps{
			Permissions: &types.PermissionSettingReq{Everyone: readListPerm},
		}).
		Save(ctx)
	require.NoError(t, err)

	// File inside trash with File.Props.Permissions MUST NOT appear.
	createFile(bobTrash, "trashedFile.txt", &types.PermissionSettingReq{
		UserExplicit: map[string]string{aliceHashID: readListPerm},
	})

	cfg := &setting.DBFS{MaxPageSize: 100}
	listFor := func(u *ent.User, args *ListArgs) *ListResult {
		nav := NewSharedWithMeNavigator(u, fileClient, shareClient, settings, nil, cfg, encoder)
		res, err := nav.Children(ctx, nil, args)
		require.NoError(t, err)
		return res
	}

	// Alice sees explicitFolder, explicitFile.txt, sameGroupFile.txt
	aliceRes := listFor(alice, &ListArgs{Page: &inventory.PaginationArgs{PageSize: 50}})
	aliceNames := make([]string, 0, len(aliceRes.Files))
	byName := make(map[string]*File, len(aliceRes.Files))
	for _, f := range aliceRes.Files {
		aliceNames = append(aliceNames, f.DisplayName())
		byName[f.DisplayName()] = f
	}
	require.ElementsMatch(t, []string{"explicitFolder", "explicitFile.txt", "sameGroupFile.txt"}, aliceNames)
	require.Equal(t, 3, aliceRes.Pagination.TotalItems)

	// Verify target URIs point directly to owner's my://<bobHashID>/... and carry sys:shared_owner without sys:shared_redirect.
	ef := byName["explicitFolder"]
	require.NotNil(t, ef.Owner())
	require.Equal(t, bob.ID, ef.Owner().ID)
	require.Equal(t, bobHashID, ef.Metadata()[MetadataSharedOwner])
	require.Empty(t, ef.Metadata()[MetadataSharedRedirect])
	require.Equal(t,
		fmt.Sprintf("%s://%s@%s/explicitFolder", constants.CloudreveScheme, bobHashID, constants.FileSystemMy),
		ef.Uri(false).String(),
	)

	esf := byName["explicitFile.txt"]
	require.Equal(t,
		fmt.Sprintf("%s://%s@%s/explicitFolder/explicitFile.txt", constants.CloudreveScheme, bobHashID, constants.FileSystemMy),
		esf.Uri(false).String(),
	)

	// Charlie sees groupFolder only
	charlieRes := listFor(charlie, &ListArgs{Page: &inventory.PaginationArgs{PageSize: 50}})
	charlieNames := make([]string, 0, len(charlieRes.Files))
	for _, f := range charlieRes.Files {
		charlieNames = append(charlieNames, f.DisplayName())
	}
	require.ElementsMatch(t, []string{"groupFolder"}, charlieNames)

	// Bob (owner) sees none of his own files
	bobRes := listFor(bob, &ListArgs{Page: &inventory.PaginationArgs{PageSize: 50}})
	require.Empty(t, bobRes.Files)

	// Search filter works
	searchRes := listFor(alice, &ListArgs{
		Page:   &inventory.PaginationArgs{PageSize: 50},
		Search: &inventory.SearchFileParameters{Name: []string{"explicit"}},
	})
	require.Len(t, searchRes.Files, 2)

	// Offset pagination works
	page0 := listFor(alice, &ListArgs{Page: &inventory.PaginationArgs{Page: 0, PageSize: 2}})
	page1 := listFor(alice, &ListArgs{Page: &inventory.PaginationArgs{Page: 1, PageSize: 2}})
	require.Len(t, page0.Files, 2)
	require.Len(t, page1.Files, 1)
	require.Equal(t, 3, page0.Pagination.TotalItems)
}

func TestSharedWithMeNavigator_LinkMode(t *testing.T) {
	ctx := context.Background()
	client, fileClient, shareClient, _, _, encoder, _, _, bob, alice, _, bobRoot, _, settings, _ :=
		setupSharedWithMeFixture(t, setting.SharedWithMeModeLink)

	readListPerm := permBoolStr(types.FilePermissionRead, types.FilePermissionList)
	aliceHashID := hashid.EncodeUserID(encoder, alice.ID)
	_, err := client.File.Create().
		SetName("aclShared.txt").
		SetOwnerID(bob.ID).
		SetParent(bobRoot).
		SetType(int(types.FileTypeFile)).
		SetSize(64).
		SetProps(&types.FileProps{
			Permissions: &types.PermissionSettingReq{
				UserExplicit: map[string]string{aliceHashID: readListPerm},
			},
		}).
		Save(ctx)
	require.NoError(t, err)

	aliceRoot, err := fileClient.Root(ctx, alice)
	require.NoError(t, err)
	_, err = client.File.Create().
		SetName("savedShortcut.txt").
		SetOwnerID(alice.ID).
		SetParent(aliceRoot).
		SetType(int(types.FileTypeFile)).
		SetIsSymbolic(true).
		Save(ctx)
	require.NoError(t, err)

	cfg := &setting.DBFS{MaxPageSize: 100}
	nav := NewSharedWithMeNavigator(alice, fileClient, shareClient, settings, nil, cfg, encoder)
	res, err := nav.Children(ctx, nil, &ListArgs{Page: &inventory.PaginationArgs{PageSize: 50}})
	require.NoError(t, err)
	require.Len(t, res.Files, 1)
	require.Equal(t, "savedShortcut.txt", res.Files[0].DisplayName())
}

func TestMyNavigator_CrossUserFileACL(t *testing.T) {
	ctx := context.Background()
	client, fileClient, shareClient, userClient, policyClient, encoder, _, _, bob, alice, charlie, bobRoot, _, settings, policy :=
		setupSharedWithMeFixture(t, setting.SharedWithMeModeACL)

	logger := logging.NewConsoleLogger(logging.LevelError)
	hub := eventhub.NewEventHub(userClient, inventory.NewFsEventClient(client, conf.SQLiteDB), settings)
	t.Cleanup(hub.Close)

	newDBFS := func(u *ent.User) fs.FileSystem {
		memo := cache.NewMemoStore("", logger)
		stateKv := cache.NewMemoStore("", logger)
		ls := lock.NewMemLS(encoder, logger)
		return NewDatabaseFS(u, fileClient, shareClient, logger, ls, settings, policyClient, encoder, userClient, memo, stateKv, nil, nil, hub)
	}

	noPerm := permBoolStr()
	readListPerm := permBoolStr(types.FilePermissionRead, types.FilePermissionList)
	fullCollabPerm := permBoolStr(
		types.FilePermissionRead,
		types.FilePermissionList,
		types.FilePermissionCreate,
		types.FilePermissionUpdate,
		types.FilePermissionDelete,
	)
	aliceHashID := hashid.EncodeUserID(encoder, alice.ID)
	bobHashID := hashid.EncodeUserID(encoder, bob.ID)

	// Bob creates:
	// - /Secret/secret.txt (no ACL)
	// - /Work/sub/doc.txt (UserExplicit[alice] = Read+List on /Work)
	// - /Work/Private/hidden.txt (UserExplicit[alice] = noPerm on /Work/Private)
	// - /Collab (UserExplicit[alice] = Read+List+Create+Update+Delete)
	secretFolder, err := client.File.Create().
		SetName("Secret").SetOwnerID(bob.ID).SetParent(bobRoot).SetType(int(types.FileTypeFolder)).Save(ctx)
	require.NoError(t, err)
	_, err = client.File.Create().
		SetName("secret.txt").SetOwnerID(bob.ID).SetParent(secretFolder).SetType(int(types.FileTypeFile)).SetSize(10).Save(ctx)
	require.NoError(t, err)

	workFolder, err := client.File.Create().
		SetName("Work").SetOwnerID(bob.ID).SetParent(bobRoot).SetType(int(types.FileTypeFolder)).
		SetProps(&types.FileProps{Permissions: &types.PermissionSettingReq{
			UserExplicit: map[string]string{aliceHashID: readListPerm},
		}}).
		Save(ctx)
	require.NoError(t, err)

	workSub, err := client.File.Create().
		SetName("sub").SetOwnerID(bob.ID).SetParent(workFolder).SetType(int(types.FileTypeFolder)).Save(ctx)
	require.NoError(t, err)
	_, err = client.File.Create().
		SetName("doc.txt").SetOwnerID(bob.ID).SetParent(workSub).SetType(int(types.FileTypeFile)).SetSize(20).Save(ctx)
	require.NoError(t, err)

	workPrivate, err := client.File.Create().
		SetName("Private").SetOwnerID(bob.ID).SetParent(workFolder).SetType(int(types.FileTypeFolder)).
		SetProps(&types.FileProps{Permissions: &types.PermissionSettingReq{
			UserExplicit: map[string]string{aliceHashID: noPerm},
		}}).
		Save(ctx)
	require.NoError(t, err)
	_, err = client.File.Create().
		SetName("hidden.txt").SetOwnerID(bob.ID).SetParent(workPrivate).SetType(int(types.FileTypeFile)).SetSize(30).Save(ctx)
	require.NoError(t, err)

	_, err = client.File.Create().
		SetName("Collab").SetOwnerID(bob.ID).SetParent(bobRoot).SetType(int(types.FileTypeFolder)).
		SetProps(&types.FileProps{Permissions: &types.PermissionSettingReq{
			UserExplicit: map[string]string{aliceHashID: fullCollabPerm},
		}}).
		Save(ctx)
	require.NoError(t, err)

	mustURI := func(raw string) *fs.URI {
		u, err := fs.NewUriFromString(raw)
		require.NoError(t, err)
		return u
	}

	aliceFS := newDBFS(alice)
	defer aliceFS.Recycle()

	// 1. Unauthorized paths must fail with ErrPermissionDenied (even non-existent paths under unauthorized root).
	_, err = aliceFS.Get(ctx, mustURI(fmt.Sprintf("cloudreve://%s@my", bobHashID)))
	require.ErrorIs(t, err, ErrPermissionDenied)
	_, err = aliceFS.Get(ctx, mustURI(fmt.Sprintf("cloudreve://%s@my/Secret/secret.txt", bobHashID)))
	require.ErrorIs(t, err, ErrPermissionDenied)
	_, err = aliceFS.Get(ctx, mustURI(fmt.Sprintf("cloudreve://%s@my/NoSuchFolder/nope.txt", bobHashID)))
	require.ErrorIs(t, err, ErrPermissionDenied)

	// 2. Charlie has no ACL on /Work.
	charlieFS := newDBFS(charlie)
	defer charlieFS.Recycle()
	_, err = charlieFS.Get(ctx, mustURI(fmt.Sprintf("cloudreve://%s@my/Work", bobHashID)))
	require.ErrorIs(t, err, ErrPermissionDenied)

	// 3. Alice can list /Work, with Private filtered out and inherited /Work/sub/doc.txt accessible.
	_, workList, err := aliceFS.List(ctx, mustURI(fmt.Sprintf("cloudreve://%s@my/Work", bobHashID)))
	require.NoError(t, err)
	require.Len(t, workList.Files, 1)
	require.Equal(t, "sub", workList.Files[0].Name())

	docFile, err := aliceFS.Get(ctx, mustURI(fmt.Sprintf("cloudreve://%s@my/Work/sub/doc.txt", bobHashID)))
	require.NoError(t, err)
	require.Equal(t, "doc.txt", docFile.Name())

	// Explicitly revoked subfolder and its descendants are denied.
	_, err = aliceFS.Get(ctx, mustURI(fmt.Sprintf("cloudreve://%s@my/Work/Private", bobHashID)))
	require.ErrorIs(t, err, ErrPermissionDenied)
	_, err = aliceFS.Get(ctx, mustURI(fmt.Sprintf("cloudreve://%s@my/Work/Private/hidden.txt", bobHashID)))
	require.ErrorIs(t, err, ErrPermissionDenied)

	// 4. Read-only Alice cannot create/rename/delete/modify permissions under /Work.
	assertOwnerOnly := func(err error) {
		require.Error(t, err)
		var appErr serializer.AppError
		if errors.As(err, &appErr) {
			require.Equal(t, fs.ErrOwnerOnly.Code, appErr.Code)
			return
		}
		require.ErrorContains(t, err, fs.ErrOwnerOnly.Msg)
	}

	_, err = aliceFS.Create(ctx, mustURI(fmt.Sprintf("cloudreve://%s@my/Work/sub/new.txt", bobHashID)), types.FileTypeFile)
	assertOwnerOnly(err)
	_, _, err = aliceFS.Rename(ctx, mustURI(fmt.Sprintf("cloudreve://%s@my/Work/sub/doc.txt", bobHashID)), "doc2.txt")
	assertOwnerOnly(err)
	err = aliceFS.SoftDelete(ctx, mustURI(fmt.Sprintf("cloudreve://%s@my/Work/sub/doc.txt", bobHashID)))
	require.Error(t, err)
	var batchErr serializer.AppError
	require.ErrorAs(t, err, &batchErr)
	require.Equal(t, serializer.CodeBatchOperationNotFullyCompleted, batchErr.Code)
	require.ErrorContains(t, err, fs.ErrOwnerOnly.Msg)

	// 5. Writable Alice CAN create, rename, and soft-delete under /Collab, AND CANNOT modify Permissions!
	created, err := aliceFS.Create(ctx, mustURI(fmt.Sprintf("cloudreve://%s@my/Collab/draft.txt", bobHashID)), types.FileTypeFile)
	require.NoError(t, err)
	require.Equal(t, bob.ID, created.OwnerID())

	_, _, err = aliceFS.Rename(ctx, mustURI(fmt.Sprintf("cloudreve://%s@my/Collab/draft.txt", bobHashID)), "final.txt")
	require.NoError(t, err)

	err = aliceFS.PatchProps(ctx, mustURI(fmt.Sprintf("cloudreve://%s@my/Collab", bobHashID)), &types.FileProps{
		Permissions: &types.PermissionSettingReq{Everyone: readListPerm},
	}, false)
	assertOwnerOnly(err)

	// Collaborator can update non-permission props (view).
	err = aliceFS.PatchProps(ctx, mustURI(fmt.Sprintf("cloudreve://%s@my/Collab", bobHashID)), &types.FileProps{
		View: &types.ExplorerView{PageSize: 50, View: "grid"},
	}, false)
	require.NoError(t, err)

	err = aliceFS.SoftDelete(ctx, mustURI(fmt.Sprintf("cloudreve://%s@my/Collab/final.txt", bobHashID)))
	require.NoError(t, err)

	// 6. Least privilege on "@my" vs explicit elevation on "@admin".
	adminPerms := &boolset.BooleanSet{}
	boolset.Set(types.GroupPermissionIsAdmin, true, adminPerms)
	adminGroup, err := client.Group.Create().SetName("admins").SetPermissions(adminPerms).SetStoragePoliciesID(policy.ID).Save(ctx)
	require.NoError(t, err)
	adminUser, err := client.User.Create().SetEmail("admin@example.com").SetNick("admin").SetStatus(user.StatusActive).SetGroupID(adminGroup.ID).Save(ctx)
	require.NoError(t, err)
	adminUser.Edges.Group = adminGroup
	adminHashID := hashid.EncodeUserID(encoder, adminUser.ID)

	// 6a. Non-admin Alice is denied access to "@admin".
	_, err = aliceFS.Get(ctx, mustURI(fmt.Sprintf("cloudreve://%s@admin", bobHashID)))
	require.ErrorIs(t, err, ErrPermissionDenied)

	// 6b. Admin accessing unshared "cloudreve://<bob>@my" is denied (least privilege on @my).
	adminFS := newDBFS(adminUser)
	defer adminFS.Recycle()
	_, err = adminFS.Get(ctx, mustURI(fmt.Sprintf("cloudreve://%s@my", bobHashID)))
	require.ErrorIs(t, err, ErrPermissionDenied)
	_, err = adminFS.Get(ctx, mustURI(fmt.Sprintf("cloudreve://%s@my/Secret/secret.txt", bobHashID)))
	require.ErrorIs(t, err, ErrPermissionDenied)

	// 6c. When Bob explicitly grants Admin collaborator ACL, Admin gets those ACL write permissions under "@my" (not stuck read-only).
	_, err = client.File.Create().
		SetName("AdminCollab").SetOwnerID(bob.ID).SetParent(bobRoot).SetType(int(types.FileTypeFolder)).
		SetProps(&types.FileProps{Permissions: &types.PermissionSettingReq{
			UserExplicit: map[string]string{adminHashID: fullCollabPerm},
		}}).
		Save(ctx)
	require.NoError(t, err)

	adminCollabFile, err := adminFS.Create(ctx, mustURI(fmt.Sprintf("cloudreve://%s@my/AdminCollab/note.txt", bobHashID)), types.FileTypeFile)
	require.NoError(t, err)
	require.Equal(t, bob.ID, adminCollabFile.OwnerID())
	require.Equal(t, fmt.Sprintf("cloudreve://%s@my/AdminCollab/note.txt", bobHashID), adminCollabFile.Uri(false).String())

	// 6d. Admin accessing "cloudreve://<bob>@admin" has full capabilities and can create, rename, move, patch Permissions, and soft-delete.
	_, adminList, err := adminFS.List(ctx, mustURI(fmt.Sprintf("cloudreve://%s@admin", bobHashID)))
	require.NoError(t, err)
	require.True(t, adminList.Props.Capability.Enabled(int(NavigatorCapabilityCreateFile)))
	require.True(t, adminList.Props.Capability.Enabled(int(NavigatorCapabilityRenameFile)))
	require.True(t, adminList.Props.Capability.Enabled(int(NavigatorCapabilityDeleteFile)))
	require.True(t, adminList.Props.Capability.Enabled(int(NavigatorCapabilityModifyProps)))
	require.Equal(t, fmt.Sprintf("cloudreve://%s@admin/", bobHashID), adminList.Parent.Uri(false).String())
	require.Equal(t, fmt.Sprintf("cloudreve://%s@my", bobHashID), adminList.Parent.Uri(true).String())

	adminManagedFolder, err := adminFS.Create(ctx, mustURI(fmt.Sprintf("cloudreve://%s@admin/AdminManaged", bobHashID)), types.FileTypeFolder)
	require.NoError(t, err)
	require.Equal(t, bob.ID, adminManagedFolder.OwnerID())

	adminManagedFile, err := adminFS.Create(ctx, mustURI(fmt.Sprintf("cloudreve://%s@admin/AdminManaged/raw.txt", bobHashID)), types.FileTypeFile)
	require.NoError(t, err)
	require.Equal(t, bob.ID, adminManagedFile.OwnerID())

	_, _, err = adminFS.Rename(ctx, mustURI(fmt.Sprintf("cloudreve://%s@admin/AdminManaged/raw.txt", bobHashID)), "renamed.txt")
	require.NoError(t, err)

	_, err = adminFS.MoveOrCopy(
		ctx,
		[]*fs.URI{mustURI(fmt.Sprintf("cloudreve://%s@admin/AdminManaged/renamed.txt", bobHashID))},
		mustURI(fmt.Sprintf("cloudreve://%s@admin/Secret", bobHashID)),
		false,
	)
	require.NoError(t, err)

	err = adminFS.PatchProps(ctx, mustURI(fmt.Sprintf("cloudreve://%s@admin/AdminManaged", bobHashID)), &types.FileProps{
		Permissions: &types.PermissionSettingReq{Everyone: readListPerm},
	}, false)
	require.NoError(t, err)

	// SoftDelete in @admin records canonical cloudreve://<bob>@my/... restore URI so Bob can restore normally.
	err = adminFS.SoftDelete(ctx, mustURI(fmt.Sprintf("cloudreve://%s@admin/Secret/renamed.txt", bobHashID)))
	require.NoError(t, err)
	softDeletedFile, err := adminFS.Get(ctx, mustURI(fmt.Sprintf("cloudreve://%s@admin/Secret/renamed.txt", bobHashID)))
	require.Error(t, err)
	require.Nil(t, softDeletedFile)

	bobFS := newDBFS(bob)
	defer bobFS.Recycle()
	_, trashList, err := bobFS.List(ctx, mustURI("cloudreve://trash"), WithFilePublicMetadata())
	require.NoError(t, err)
	var foundRestoreURI string
	for _, tf := range trashList.Files {
		if v, ok := tf.Metadata()[MetadataRestoreUri]; ok && v == fmt.Sprintf("cloudreve://%s@my/Secret/renamed.txt", bobHashID) {
			foundRestoreURI = v
		}
	}
	require.Equal(t, fmt.Sprintf("cloudreve://%s@my/Secret/renamed.txt", bobHashID), foundRestoreURI)

	// Capacity checks target owner's used storage rather than requester's storage.
	bobWithGroup, err := userClient.GetByID(context.WithValue(ctx, inventory.LoadUserGroup{}, true), bob.ID)
	require.NoError(t, err)
	bobWithGroup.Storage = 1234
	adminUser.Storage = 9999
	capInfo, err := adminFS.Capacity(ctx, bobWithGroup)
	require.NoError(t, err)
	require.EqualValues(t, 1234, capInfo.Used)
}
