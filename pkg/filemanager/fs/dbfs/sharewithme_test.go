package dbfs

import (
	"context"
	"database/sql"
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
	"github.com/cloudreve/Cloudreve/v4/pkg/conf"
	"github.com/cloudreve/Cloudreve/v4/pkg/hashid"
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

func permBoolStr(flags ...types.FilePermission) string {
	bs := &boolset.BooleanSet{0}
	for _, f := range flags {
		boolset.Set(f, true, bs)
	}
	s, _ := bs.String()
	return s
}

func setupSharedWithMeFixture(t *testing.T, mode setting.SharedWithMeMode) (
	*ent.Client, inventory.FileClient, inventory.ShareClient, hashid.Encoder,
	*ent.Group, *ent.Group, *ent.User, *ent.User, *ent.User,
	*ent.File, *ent.File, *stubSharedWithMeSettings,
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

	groupPerms := &boolset.BooleanSet{}
	boolset.Set(types.GroupPermissionShareDownload, true, groupPerms)

	groupA, err := client.Group.Create().SetName("groupA").SetPermissions(groupPerms).Save(ctx)
	require.NoError(t, err)
	groupB, err := client.Group.Create().SetName("groupB").SetPermissions(groupPerms).Save(ctx)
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
		Save(ctx)
	require.NoError(t, err)

	_, err = client.File.Create().
		SetName(inventory.RootFolderName).
		SetOwnerID(charlie.ID).
		SetType(int(types.FileTypeFolder)).
		Save(ctx)
	require.NoError(t, err)

	fileClient := inventory.NewFileClient(client, conf.SQLiteDB, encoder)
	shareClient := inventory.NewShareClient(client, conf.SQLiteDB, encoder)
	settings := &stubSharedWithMeSettings{mode: mode}

	return client, fileClient, shareClient, encoder, groupA, groupB, bob, alice, charlie, bobRoot, bobTrash, settings
}

func TestSharedWithMeNavigator_ACLMode(t *testing.T) {
	ctx := context.Background()
	client, fileClient, shareClient, encoder, _, groupB, bob, alice, charlie, bobRoot, bobTrash, settings :=
		setupSharedWithMeFixture(t, setting.SharedWithMeModeACL)

	noPerm := permBoolStr()
	readListPerm := permBoolStr(types.FilePermissionRead, types.FilePermissionList)
	aliceHashID := hashid.EncodeUserID(encoder, alice.ID)
	bobHashID := hashid.EncodeUserID(encoder, bob.ID)
	groupBHashID := hashid.EncodeGroupID(encoder, groupB.ID)

	createFolder := func(parent *ent.File, name string) *ent.File {
		f, err := client.File.Create().
			SetName(name).
			SetOwnerID(bob.ID).
			SetParent(parent).
			SetType(int(types.FileTypeFolder)).
			Save(ctx)
		require.NoError(t, err)
		return f
	}
	createFile := func(parent *ent.File, name string) *ent.File {
		f, err := client.File.Create().
			SetName(name).
			SetOwnerID(bob.ID).
			SetParent(parent).
			SetType(int(types.FileTypeFile)).
			SetSize(128).
			Save(ctx)
		require.NoError(t, err)
		return f
	}
	createShare := func(target *ent.File, password string, expires *time.Time, perms *types.PermissionSettingReq) *ent.Share {
		q := client.Share.Create().
			SetUserID(bob.ID).
			SetFileID(target.ID).
			SetProps(&types.ShareProps{Permissions: perms})
		if password != "" {
			q.SetPassword(password)
		}
		if expires != nil {
			q.SetExpires(*expires)
		}
		s, err := q.Save(ctx)
		require.NoError(t, err)
		return s
	}

	explicitFolder := createFolder(bobRoot, "explicitFolder")
	sExplicitFolder := createShare(explicitFolder, "", nil, &types.PermissionSettingReq{
		UserExplicit: map[string]string{aliceHashID: readListPerm},
		Everyone:     noPerm,
		Anonymous:    noPerm,
	})

	explicitFile := createFile(bobRoot, "explicitFile.txt")
	sExplicitFile := createShare(explicitFile, "", nil, &types.PermissionSettingReq{
		UserExplicit: map[string]string{aliceHashID: readListPerm},
		Everyone:     noPerm,
		Anonymous:    noPerm,
	})

	groupFolder := createFolder(bobRoot, "groupFolder")
	createShare(groupFolder, "", nil, &types.PermissionSettingReq{
		GroupExplicit: map[string]string{groupBHashID: readListPerm},
		Everyone:      noPerm,
		Anonymous:     noPerm,
	})

	sameGroupFile := createFile(bobRoot, "sameGroupFile.txt")
	createShare(sameGroupFile, "", nil, &types.PermissionSettingReq{
		SameGroup: readListPerm,
		Everyone:  noPerm,
		Anonymous: noPerm,
	})

	publicFile := createFile(bobRoot, "publicFile.txt")
	createShare(publicFile, "", nil, &types.PermissionSettingReq{
		Everyone:  readListPerm,
		Anonymous: noPerm,
	})

	privateFile := createFile(bobRoot, "privatePasswordFile.txt")
	createShare(privateFile, "123456", nil, &types.PermissionSettingReq{
		Everyone:  readListPerm,
		Anonymous: readListPerm,
	})

	past := time.Now().Add(-time.Hour)
	expiredFile := createFile(bobRoot, "expiredFile.txt")
	createShare(expiredFile, "", &past, &types.PermissionSettingReq{
		Everyone:  readListPerm,
		Anonymous: readListPerm,
	})

	trashedFile := createFile(bobTrash, "trashedFile.txt")
	createShare(trashedFile, "", nil, &types.PermissionSettingReq{
		Everyone:  readListPerm,
		Anonymous: readListPerm,
	})

	cfg := &setting.DBFS{MaxPageSize: 100}
	listFor := func(u *ent.User, args *ListArgs) *ListResult {
		nav := NewSharedWithMeNavigator(u, fileClient, shareClient, settings, nil, cfg, encoder)
		res, err := nav.Children(ctx, nil, args)
		require.NoError(t, err)
		return res
	}

	// Alice sees explicitFolder, explicitFile.txt, sameGroupFile.txt, publicFile.txt
	aliceRes := listFor(alice, &ListArgs{Page: &inventory.PaginationArgs{PageSize: 50}})
	aliceNames := make([]string, 0, len(aliceRes.Files))
	byName := make(map[string]*File, len(aliceRes.Files))
	for _, f := range aliceRes.Files {
		aliceNames = append(aliceNames, f.DisplayName())
		byName[f.DisplayName()] = f
	}
	require.ElementsMatch(t, []string{"explicitFolder", "explicitFile.txt", "sameGroupFile.txt", "publicFile.txt"}, aliceNames)
	require.Equal(t, 4, aliceRes.Pagination.TotalItems)

	// Verify metadata and ownership on folder & single file
	ef := byName["explicitFolder"]
	require.NotNil(t, ef.Owner())
	require.Equal(t, bob.ID, ef.Owner().ID)
	require.Equal(t, bobHashID, ef.Metadata()[MetadataSharedOwner])
	require.Equal(t,
		fmt.Sprintf("%s://%s@%s", constants.CloudreveScheme, hashid.EncodeShareID(encoder, sExplicitFolder.ID), constants.FileSystemShare),
		ef.Metadata()[MetadataSharedRedirect],
	)

	esf := byName["explicitFile.txt"]
	require.Equal(t,
		fmt.Sprintf("%s://%s@%s/explicitFile.txt", constants.CloudreveScheme, hashid.EncodeShareID(encoder, sExplicitFile.ID), constants.FileSystemShare),
		esf.Metadata()[MetadataSharedRedirect],
	)

	// Charlie sees groupFolder and publicFile.txt
	charlieRes := listFor(charlie, &ListArgs{Page: &inventory.PaginationArgs{PageSize: 50}})
	charlieNames := make([]string, 0, len(charlieRes.Files))
	for _, f := range charlieRes.Files {
		charlieNames = append(charlieNames, f.DisplayName())
	}
	require.ElementsMatch(t, []string{"groupFolder", "publicFile.txt"}, charlieNames)

	// Bob (owner) sees none of his own shares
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
	require.Len(t, page1.Files, 2)
	require.Equal(t, 4, page0.Pagination.TotalItems)
	require.NotEqual(t, page0.Files[0].DisplayName(), page1.Files[0].DisplayName())
}

func TestSharedWithMeNavigator_LinkMode(t *testing.T) {
	ctx := context.Background()
	client, fileClient, shareClient, encoder, _, _, bob, alice, _, bobRoot, _, settings :=
		setupSharedWithMeFixture(t, setting.SharedWithMeModeLink)

	readListPerm := permBoolStr(types.FilePermissionRead, types.FilePermissionList)
	publicFile, err := client.File.Create().
		SetName("publicFile.txt").
		SetOwnerID(bob.ID).
		SetParent(bobRoot).
		SetType(int(types.FileTypeFile)).
		SetSize(64).
		Save(ctx)
	require.NoError(t, err)

	_, err = client.Share.Create().
		SetUserID(bob.ID).
		SetFileID(publicFile.ID).
		SetProps(&types.ShareProps{
			Permissions: &types.PermissionSettingReq{Everyone: readListPerm},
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
