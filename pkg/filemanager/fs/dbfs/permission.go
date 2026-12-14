package dbfs

import (
	"strconv"

	"github.com/cloudreve/Cloudreve/v4/ent"
	"github.com/cloudreve/Cloudreve/v4/inventory"
	"github.com/cloudreve/Cloudreve/v4/inventory/types"
	"github.com/cloudreve/Cloudreve/v4/pkg/boolset"
	"github.com/cloudreve/Cloudreve/v4/pkg/hashid"
)

type aclNavigator interface {
	IsACLControlled() bool
	HasPermission(perm types.FilePermission) bool
}

// DefaultSharePermission returns the default base64 encoded permission (read + list).
func DefaultSharePermission() string {
	bs := &boolset.BooleanSet{}
	boolset.Set(types.FilePermissionRead, true, bs)
	boolset.Set(types.FilePermissionList, true, bs)
	s, _ := bs.String()
	return s
}

// FullSharePermission returns full permission (read, update, create, delete, share, list).
func FullSharePermission() string {
	bs := &boolset.BooleanSet{}
	boolset.Set(types.FilePermissionRead, true, bs)
	boolset.Set(types.FilePermissionUpdate, true, bs)
	boolset.Set(types.FilePermissionCreate, true, bs)
	boolset.Set(types.FilePermissionDelete, true, bs)
	boolset.Set(types.FilePermissionShare, true, bs)
	boolset.Set(types.FilePermissionList, true, bs)
	s, _ := bs.String()
	return s
}

// EvaluateSharePermission calculates the effective FilePermission base64 string for a given requester on a share.
func EvaluateSharePermission(setting *types.PermissionSettingReq, requester *ent.User, owner *ent.User, encoder hashid.Encoder) string {
	// The owner always has full permissions.
	if requester != nil && owner != nil && requester.ID == owner.ID {
		return FullSharePermission()
	}
	// Administrators are intentionally NOT special-cased: they must obey the
	// share's permission settings like any other requester. Admins browse user
	// files through the user's "my" file system instead.

	if setting == nil {
		return DefaultSharePermission()
	}

	// 1. Anonymous requester
	if requester == nil || inventory.IsAnonymousUser(requester) {
		if setting.Anonymous != "" {
			return setting.Anonymous
		}
		return DefaultSharePermission()
	}

	// 2. User-explicit
	uidStr := strconv.Itoa(requester.ID)
	var encodedUID string
	if encoder != nil {
		encodedUID = hashid.EncodeUserID(encoder, requester.ID)
	}
	if setting.UserExplicit != nil {
		if perm, ok := setting.UserExplicit[uidStr]; ok && perm != "" {
			return perm
		}
		if encodedUID != "" {
			if perm, ok := setting.UserExplicit[encodedUID]; ok && perm != "" {
				return perm
			}
		}
	}

	// 3. Group-explicit
	if requester.Edges.Group != nil && setting.GroupExplicit != nil {
		gidStr := strconv.Itoa(requester.Edges.Group.ID)
		var encodedGID string
		if encoder != nil {
			encodedGID = hashid.EncodeGroupID(encoder, requester.Edges.Group.ID)
		}
		if perm, ok := setting.GroupExplicit[gidStr]; ok && perm != "" {
			return perm
		}
		if encodedGID != "" {
			if perm, ok := setting.GroupExplicit[encodedGID]; ok && perm != "" {
				return perm
			}
		}
	}

	// 4. Same group
	if requester.Edges.Group != nil && owner != nil && owner.Edges.Group != nil && requester.Edges.Group.ID == owner.Edges.Group.ID {
		if setting.SameGroup != "" {
			return setting.SameGroup
		}
	}

	// 5. Everyone
	if setting.Everyone != "" {
		return setting.Everyone
	}

	// 6. Other
	if setting.Other != "" {
		return setting.Other
	}

	// 7. Fallback to Anonymous setting or default
	if setting.Anonymous != "" {
		return setting.Anonymous
	}

	return DefaultSharePermission()
}

// EvaluateFilePermission calculates the effective FilePermission base64 string for
// a given requester on a file with explicit File.Props.Permissions. Returns "" if
// no matching rule exists (no implicit fallback to DefaultSharePermission).
func EvaluateFilePermission(setting *types.PermissionSettingReq, requester *ent.User, owner *ent.User, encoder hashid.Encoder) string {
	if requester != nil && owner != nil && requester.ID == owner.ID {
		return FullSharePermission()
	}

	if setting == nil || requester == nil || inventory.IsAnonymousUser(requester) {
		return ""
	}

	// 1. User-explicit
	uidStr := strconv.Itoa(requester.ID)
	var encodedUID string
	if encoder != nil {
		encodedUID = hashid.EncodeUserID(encoder, requester.ID)
	}
	if setting.UserExplicit != nil {
		if perm, ok := setting.UserExplicit[uidStr]; ok && perm != "" {
			return perm
		}
		if encodedUID != "" {
			if perm, ok := setting.UserExplicit[encodedUID]; ok && perm != "" {
				return perm
			}
		}
	}

	// 2. Group-explicit
	if requester.Edges.Group != nil && setting.GroupExplicit != nil {
		gidStr := strconv.Itoa(requester.Edges.Group.ID)
		var encodedGID string
		if encoder != nil {
			encodedGID = hashid.EncodeGroupID(encoder, requester.Edges.Group.ID)
		}
		if perm, ok := setting.GroupExplicit[gidStr]; ok && perm != "" {
			return perm
		}
		if encodedGID != "" {
			if perm, ok := setting.GroupExplicit[encodedGID]; ok && perm != "" {
				return perm
			}
		}
	}

	// 3. Same group
	if requester.Edges.Group != nil && owner != nil && owner.Edges.Group != nil && requester.Edges.Group.ID == owner.Edges.Group.ID {
		if setting.SameGroup != "" {
			return setting.SameGroup
		}
	}

	// 4. Everyone
	if setting.Everyone != "" {
		return setting.Everyone
	}

	// 5. Other
	if setting.Other != "" {
		return setting.Other
	}

	return ""
}

// IsExplicitlyTargeted returns true if requester matches an explicit user, explicit
// group, or same-group entry in setting (ignoring Everyone/Other/Anonymous).
func IsExplicitlyTargeted(setting *types.PermissionSettingReq, requester *ent.User, owner *ent.User, encoder hashid.Encoder) bool {
	if setting == nil || requester == nil || inventory.IsAnonymousUser(requester) {
		return false
	}
	if owner != nil && requester.ID == owner.ID {
		return false
	}

	if setting.UserExplicit != nil {
		uidStr := strconv.Itoa(requester.ID)
		if perm, ok := setting.UserExplicit[uidStr]; ok && perm != "" {
			return true
		}
		if encoder != nil {
			encodedUID := hashid.EncodeUserID(encoder, requester.ID)
			if perm, ok := setting.UserExplicit[encodedUID]; ok && perm != "" {
				return true
			}
		}
	}

	if requester.Edges.Group != nil && setting.GroupExplicit != nil {
		gidStr := strconv.Itoa(requester.Edges.Group.ID)
		if perm, ok := setting.GroupExplicit[gidStr]; ok && perm != "" {
			return true
		}
		if encoder != nil {
			encodedGID := hashid.EncodeGroupID(encoder, requester.Edges.Group.ID)
			if perm, ok := setting.GroupExplicit[encodedGID]; ok && perm != "" {
				return true
			}
		}
	}

	if requester.Edges.Group != nil && owner != nil && owner.Edges.Group != nil &&
		requester.Edges.Group.ID == owner.Edges.Group.ID && setting.SameGroup != "" {
		return true
	}

	return false
}

func hasAnyFilePerm(permStr string, perms ...types.FilePermission) bool {
	if permStr == "" {
		return false
	}
	bs, err := boolset.FromString(permStr)
	if err != nil {
		return false
	}
	for _, p := range perms {
		if bs.Enabled(int(p)) {
			return true
		}
	}
	return false
}

func capabilitiesFromFilePerm(permStr string, forMyFS bool) *boolset.BooleanSet {
	cap := &boolset.BooleanSet{}
	bs, err := boolset.FromString(permStr)
	if err != nil {
		return cap
	}

	boolset.Sets(map[NavigatorCapability]bool{
		NavigatorCapabilityLockFile:    true,
		NavigatorCapabilityInfo:        true,
		NavigatorCapabilityEnterFolder: true,
	}, cap)

	if bs.Enabled(int(types.FilePermissionList)) || bs.Enabled(int(types.FilePermissionRead)) {
		boolset.Set(NavigatorCapabilityListChildren, true, cap)
	}

	if bs.Enabled(int(types.FilePermissionRead)) {
		boolset.Sets(map[NavigatorCapability]bool{
			NavigatorCapabilityDownloadFile:  true,
			NavigatorCapabilityGenerateThumb: true,
		}, cap)
	}

	if bs.Enabled(int(types.FilePermissionUpdate)) {
		boolset.Sets(map[NavigatorCapability]bool{
			NavigatorCapabilityRenameFile:     true,
			NavigatorCapabilityModifyProps:    true,
			NavigatorCapabilityUpdateMetadata: true,
			NavigatorCapabilityVersionControl: true,
		}, cap)
	}

	if bs.Enabled(int(types.FilePermissionCreate)) {
		boolset.Sets(map[NavigatorCapability]bool{
			NavigatorCapabilityCreateFile: true,
			NavigatorCapabilityUploadFile: true,
		}, cap)
		if forMyFS {
			boolset.Sets(map[NavigatorCapability]bool{
				NavigatorCapabilityMoveToMy: true,
				NavigatorCapabilityCopyToMy: true,
			}, cap)
		} else {
			boolset.Sets(map[NavigatorCapability]bool{
				NavigatorCapabilityMoveToShare: true,
				NavigatorCapabilityCopyToShare: true,
			}, cap)
		}
	}

	if bs.Enabled(int(types.FilePermissionDelete)) {
		boolset.Sets(map[NavigatorCapability]bool{
			NavigatorCapabilityDeleteFile: true,
			NavigatorCapabilitySoftDelete: true,
		}, cap)
	}

	if bs.Enabled(int(types.FilePermissionShare)) {
		boolset.Set(NavigatorCapabilityShare, true, cap)
	}

	return cap
}
