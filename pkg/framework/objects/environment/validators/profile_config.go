package validators

import (
	"context"

	"github.com/dbt-labs/terraform-provider-dbtcloud/pkg/dbt_cloud"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// attributeGetter is what a config, a plan and a state have in common.
type attributeGetter interface {
	GetAttribute(ctx context.Context, path path.Path, target interface{}) diag.Diagnostics
}

// profileManagedFields are the attributes whose values the API copies from the
// environment's primary profile.
var profileManagedFields = []string{"connection_id", "credential_id", "extended_attributes_id"}

// directFieldsSetIn returns the profile-managed attributes that have a value in source.
func directFieldsSetIn(ctx context.Context, source attributeGetter) []string {
	var setFields []string
	for _, field := range profileManagedFields {
		var val types.Int64
		if diags := source.GetAttribute(ctx, path.Root(field), &val); diags.HasError() {
			continue
		}
		if !val.IsNull() && !val.IsUnknown() && val.ValueInt64() != 0 {
			setFields = append(setFields, field)
		}
	}
	return setFields
}

// profileBinding is one element of connection_profiles. Unknown is true when the element
// itself is not known yet.
type profileBinding struct {
	ProfileID types.Int64
	Tag       types.String
	Unknown   bool
}

func (b profileBinding) isDefault() bool {
	return !b.Unknown && !b.Tag.IsUnknown() && b.Tag.ValueString() == dbt_cloud.ProfileBindingTagDefault
}

// profileBindings reads the elements of connection_profiles without failing on unknown values.
func profileBindings(set types.Set) []profileBinding {
	bindings := []profileBinding{}
	for _, element := range set.Elements() {
		object, isObject := element.(types.Object)
		if !isObject || object.IsUnknown() || object.IsNull() {
			bindings = append(bindings, profileBinding{Unknown: true})
			continue
		}
		binding := profileBinding{ProfileID: types.Int64Unknown(), Tag: types.StringUnknown()}
		if profileID, ok := object.Attributes()["profile_id"].(types.Int64); ok {
			binding.ProfileID = profileID
		}
		if tag, ok := object.Attributes()["tag"].(types.String); ok {
			binding.Tag = tag
		}
		bindings = append(bindings, binding)
	}
	return bindings
}

// defaultProfileID returns the profile of the `default` binding in connection_profiles:
// null when there is none, unknown when it cannot be told yet.
func defaultProfileID(set types.Set) types.Int64 {
	if set.IsNull() {
		return types.Int64Null()
	}
	if set.IsUnknown() {
		return types.Int64Unknown()
	}

	undecided := false
	for _, binding := range profileBindings(set) {
		if binding.isDefault() {
			return binding.ProfileID
		}
		if binding.Unknown || binding.Tag.IsUnknown() {
			undecided = true
		}
	}
	if undecided {
		return types.Int64Unknown()
	}
	return types.Int64Null()
}

// effectiveDefaultProfile returns the profile that source makes the environment's primary
// profile, through primary_profile_id or through the `default` binding of
// connection_profiles. It is null when source sets neither.
func effectiveDefaultProfile(ctx context.Context, source attributeGetter) types.Int64 {
	var primaryProfileID types.Int64
	if diags := source.GetAttribute(ctx, path.Root("primary_profile_id"), &primaryProfileID); !diags.HasError() &&
		!primaryProfileID.IsNull() {
		return primaryProfileID
	}

	var connectionProfiles types.Set
	if diags := source.GetAttribute(ctx, path.Root("connection_profiles"), &connectionProfiles); diags.HasError() {
		return types.Int64Null()
	}
	return defaultProfileID(connectionProfiles)
}
