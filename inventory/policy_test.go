package inventory

import (
	"context"
	stdsql "database/sql"
	"path/filepath"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/cloudreve/Cloudreve/v4/ent"
	_ "github.com/cloudreve/Cloudreve/v4/ent/runtime"
	"github.com/cloudreve/Cloudreve/v4/inventory/types"
	"github.com/cloudreve/Cloudreve/v4/pkg/boolset"
	"github.com/stretchr/testify/require"
)

func TestMergeMultiPolicyGroups(t *testing.T) {
	db, err := stdsql.Open("sqlite3", filepath.Join(t.TempDir(), "policy.db")+"?_fk=1")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	client := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.SQLite, db)))
	t.Cleanup(func() { require.NoError(t, client.Close()) })

	ctx := context.Background()
	require.NoError(t, client.Schema.Create(ctx))

	p1, err := client.StoragePolicy.Create().SetName("Primary").SetType(types.PolicyTypeLocal).Save(ctx)
	require.NoError(t, err)
	p2, err := client.StoragePolicy.Create().SetName("Secondary OSS").SetType(types.PolicyTypeOss).Save(ctx)
	require.NoError(t, err)
	p3, err := client.StoragePolicy.Create().SetName("Unbound").SetType(types.PolicyTypeS3).Save(ctx)
	require.NoError(t, err)

	// Group has p1 as legacy FK primary AND [p1, p2] in Settings.StoragePolicies.
	g, err := client.Group.Create().
		SetName("Users").
		SetPermissions(&boolset.BooleanSet{}).
		SetStoragePoliciesID(p1.ID).
		SetSettings(&types.GroupSetting{StoragePolicies: []int{p1.ID, p2.ID}}).
		Save(ctx)
	require.NoError(t, err)

	policyClient := NewStoragePolicyClient(client, nil)
	loadCtx := context.WithValue(ctx, LoadStoragePolicyGroup{}, true)
	loadCtx = context.WithValue(loadCtx, SkipStoragePolicyCache{}, true)

	gotP1, err := policyClient.GetPolicyByID(loadCtx, p1.ID)
	require.NoError(t, err)
	require.Len(t, gotP1.Edges.Groups, 1) // deduplicated
	require.Equal(t, g.ID, gotP1.Edges.Groups[0].ID)

	gotP2, err := policyClient.GetPolicyByID(loadCtx, p2.ID)
	require.NoError(t, err)
	require.Len(t, gotP2.Edges.Groups, 1) // secondary policy now shows bound group
	require.Equal(t, g.ID, gotP2.Edges.Groups[0].ID)

	gotP3, err := policyClient.GetPolicyByID(loadCtx, p3.ID)
	require.NoError(t, err)
	require.Empty(t, gotP3.Edges.Groups)
}
