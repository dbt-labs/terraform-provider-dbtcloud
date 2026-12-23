package validators

import (
	"context"
	"fmt"
	"strings"

	"github.com/dbt-labs/terraform-provider-dbtcloud/pkg/dbt_cloud"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// MaxConnectionProfiles is how many connection profiles the API lets an environment bind.
const MaxConnectionProfiles = 2

// ConnectionProfilesValidator checks connection_profiles against the rules of the API, so
// that mistakes are reported at plan time:
//   - not alongside primary_profile_id, connection_id, credential_id or
//     extended_attributes_id: the `default` binding decides all four;
//   - only on deployment environments;
//   - at most MaxConnectionProfiles profiles, each of them once;
//   - exactly one profile with the `default` tag.
//
// Values that are not known yet are not checked.
type ConnectionProfilesValidator struct{}

func (v ConnectionProfilesValidator) Description(ctx context.Context) string {
	return v.MarkdownDescription(ctx)
}

func (v ConnectionProfilesValidator) MarkdownDescription(_ context.Context) string {
	return fmt.Sprintf(
		"Requires exactly one profile with the `default` tag and at most %d profiles, on a deployment environment, "+
			"without `primary_profile_id`, `connection_id`, `credential_id` or `extended_attributes_id`.",
		MaxConnectionProfiles,
	)
}

func (v ConnectionProfilesValidator) ValidateSet(ctx context.Context, req validator.SetRequest, resp *validator.SetResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}

	if setFields := directFieldsSetIn(ctx, req.Config); len(setFields) > 0 {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Conflicting profile and direct field configuration",
			fmt.Sprintf(
				"When connection_profiles is set, the API determines connection_id, credential_id and "+
					"extended_attributes_id from the profile with the `default` tag. Remove %s and manage "+
					"the values through the dbtcloud_profile resource instead.",
				strings.Join(setFields, ", "),
			),
		)
	}

	var primaryProfileID types.Int64
	if diags := req.Config.GetAttribute(ctx, path.Root("primary_profile_id"), &primaryProfileID); !diags.HasError() &&
		!primaryProfileID.IsNull() && !primaryProfileID.IsUnknown() {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Conflicting profile configuration",
			"primary_profile_id and connection_profiles cannot both be set. The profile with the `default` tag "+
				"in connection_profiles is the primary profile of the environment: remove primary_profile_id.",
		)
	}

	var environmentType types.String
	if diags := req.Config.GetAttribute(ctx, path.Root("type"), &environmentType); !diags.HasError() &&
		!environmentType.IsNull() && !environmentType.IsUnknown() && environmentType.ValueString() != "deployment" {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Connection profiles on a non-deployment environment",
			fmt.Sprintf(
				"connection_profiles can only be set on environments of type deployment, not %s.",
				environmentType.ValueString(),
			),
		)
	}

	bindings := profileBindings(req.ConfigValue)

	if len(bindings) > MaxConnectionProfiles {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Too many connection profiles",
			fmt.Sprintf(
				"At most %d connection profiles can be bound to an environment, got %d.",
				MaxConnectionProfiles, len(bindings),
			),
		)
	}

	seen := map[int64]bool{}
	reported := map[int64]bool{}
	for _, binding := range bindings {
		if binding.Unknown || binding.ProfileID.IsUnknown() || binding.ProfileID.IsNull() {
			continue
		}
		profileID := binding.ProfileID.ValueInt64()
		if seen[profileID] && !reported[profileID] {
			reported[profileID] = true
			resp.Diagnostics.AddAttributeError(
				req.Path,
				"Duplicate connection profile",
				fmt.Sprintf("Connection profile %d is listed more than once. A profile can be bound to an environment only once.", profileID),
			)
		}
		seen[profileID] = true
	}

	defaults := 0
	for _, binding := range bindings {
		if binding.Unknown || binding.Tag.IsUnknown() {
			// cannot count the default profiles before every tag is known
			return
		}
		if binding.isDefault() {
			defaults++
		}
	}
	if defaults != 1 {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Invalid default connection profile",
			fmt.Sprintf(
				"Exactly one connection profile must have tag = %q, got %d. "+
					"That profile is the primary profile of the environment.",
				dbt_cloud.ProfileBindingTagDefault, defaults,
			),
		)
	}
}
