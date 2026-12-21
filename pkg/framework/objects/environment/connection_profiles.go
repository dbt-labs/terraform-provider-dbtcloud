package environment

import (
	"context"
	"fmt"
	"sort"

	"github.com/dbt-labs/terraform-provider-dbtcloud/pkg/dbt_cloud"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// ConnectionProfileModel is one element of connection_profiles.
type ConnectionProfileModel struct {
	ProfileID types.Int64  `tfsdk:"profile_id"`
	Tag       types.String `tfsdk:"tag"`
}

var connectionProfileObjectType = types.ObjectType{
	AttrTypes: map[string]attr.Type{
		"profile_id": types.Int64Type,
		"tag":        types.StringType,
	},
}

func nullConnectionProfiles() types.Set {
	return types.SetNull(connectionProfileObjectType)
}

// bindingsFromSet converts connection_profiles to the bindings to send to the API, the
// default one first. It returns nil for a null or unknown set.
func bindingsFromSet(ctx context.Context, connectionProfiles types.Set) ([]dbt_cloud.ProfileBinding, diag.Diagnostics) {
	if connectionProfiles.IsNull() || connectionProfiles.IsUnknown() {
		return nil, nil
	}

	var models []ConnectionProfileModel
	diags := connectionProfiles.ElementsAs(ctx, &models, false)
	if diags.HasError() {
		return nil, diags
	}

	bindings := make([]dbt_cloud.ProfileBinding, 0, len(models))
	for _, model := range models {
		bindings = append(bindings, dbt_cloud.ProfileBinding{
			ConnectionProfileID: int(model.ProfileID.ValueInt64()),
			Tag:                 model.Tag.ValueString(),
		})
	}
	sort.SliceStable(bindings, func(i, j int) bool {
		if bindings[i].IsDefault() != bindings[j].IsDefault() {
			return bindings[i].IsDefault()
		}
		return bindings[i].ConnectionProfileID < bindings[j].ConnectionProfileID
	})
	return bindings, diags
}

// bindingsToSet converts the bindings returned by the API to connection_profiles. A
// binding without a tag is stored with a null tag, as it is written in a configuration.
func bindingsToSet(bindings []dbt_cloud.ProfileBinding) (types.Set, diag.Diagnostics) {
	elements := make([]attr.Value, 0, len(bindings))
	for _, binding := range bindings {
		tag := types.StringNull()
		if binding.Tag != "" {
			tag = types.StringValue(binding.Tag)
		}
		element, diags := types.ObjectValue(connectionProfileObjectType.AttrTypes, map[string]attr.Value{
			"profile_id": types.Int64Value(int64(binding.ConnectionProfileID)),
			"tag":        tag,
		})
		if diags.HasError() {
			return nullConnectionProfiles(), diags
		}
		elements = append(elements, element)
	}
	return types.SetValue(connectionProfileObjectType, elements)
}

// defaultProfileID returns the profile of the `default` binding, or 0 when there is none.
func defaultProfileID(bindings []dbt_cloud.ProfileBinding) int {
	for _, binding := range bindings {
		if binding.IsDefault() {
			return binding.ConnectionProfileID
		}
	}
	return 0
}

// profileRunWarningMessages says, for each reason the API gives, why a bound profile cannot run.
var profileRunWarningMessages = map[string]string{
	"duplicate_adapter_type":         "it uses the same adapter type as another connection profile bound to this environment",
	"unsupported_additional_adapter": "its adapter type is not supported for an additional connection profile",
	"missing_credentials":            "it has no active credentials",
	"unsupported_dbt_version":        "the dbt version of this environment does not support additional connection profiles",
}

// profileRunWarningDiagnostics turns the warnings of the API into Terraform warnings. The
// bindings are saved in spite of them, so they never fail an apply.
func profileRunWarningDiagnostics(warnings []dbt_cloud.ProfileRunWarning) diag.Diagnostics {
	var diags diag.Diagnostics
	for _, warning := range warnings {
		message, known := profileRunWarningMessages[warning.Reason]
		if !known {
			message = warning.Reason
		}
		diags.AddAttributeWarning(
			path.Root("connection_profiles"),
			"Connection profile cannot run",
			fmt.Sprintf(
				"Connection profile %d is bound to the environment but cannot run: %s (%s).",
				warning.ConnectionProfileID, message, warning.Reason,
			),
		)
	}
	return diags
}

// describeBindingsError explains an error of the profile bindings endpoint, which answers
// 404 when multi-adapter support is not enabled for the account.
func describeBindingsError(projectID int, environmentID int, err error) string {
	description := describeError(projectID, environmentID, err)
	if dbt_cloud.IsEndpointNotFound(err) {
		description += "\n\nconnection_profiles requires multi-adapter support, which may not be enabled for this " +
			"dbt account, and a deployment environment. Remove connection_profiles and use primary_profile_id " +
			"if the feature is not available."
	}
	return description
}
