package environment

import (
	"fmt"

	"github.com/dbt-labs/terraform-provider-dbtcloud/pkg/dbt_cloud"
	"github.com/dbt-labs/terraform-provider-dbtcloud/pkg/helper"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func int64FromAPI(value *int) types.Int64 {
	return types.Int64PointerValue(helper.IntPointerToInt64Pointer(value))
}

// connectionIDFromAPI converts the API connection_id pointer to a types.Int64 value,
// treating nil and 0 as "not set" (null) so Terraform doesn't see a spurious diff.
func connectionIDFromAPI(id *int) types.Int64 {
	if id != nil && *id != 0 {
		return types.Int64Value(int64(*id))
	}
	return types.Int64Null()
}

func resourceID(projectID int64, environmentID int64) types.String {
	return types.StringValue(fmt.Sprintf("%d%s%d", projectID, dbt_cloud.ID_DELIMITER, environmentID))
}

// newCreateEnvironmentRequest builds the API request for a planned environment. Null and
// unknown values read as zero values, which the client leaves out of the request.
func newCreateEnvironmentRequest(plan EnvironmentResourceModel) dbt_cloud.CreateEnvironmentRequest {
	var enableDbtState *bool
	if !plan.EnableDbtState.IsNull() && !plan.EnableDbtState.IsUnknown() {
		enableDbtState = plan.EnableDbtState.ValueBoolPointer()
	}

	return dbt_cloud.CreateEnvironmentRequest{
		IsActive:                plan.IsActive.ValueBool(),
		ProjectID:               int(plan.ProjectID.ValueInt64()),
		Name:                    plan.Name.ValueString(),
		DbtVersion:              plan.DbtVersion.ValueString(),
		Type:                    plan.Type.ValueString(),
		UseCustomBranch:         plan.UseCustomBranch.ValueBool(),
		CustomBranch:            plan.CustomBranch.ValueString(),
		CredentialID:            int(plan.CredentialID.ValueInt64()),
		DeploymentType:          plan.DeploymentType.ValueString(),
		ExtendedAttributesID:    int(plan.ExtendedAttributesID.ValueInt64()),
		ConnectionID:            int(plan.ConnectionID.ValueInt64()),
		EnableModelQueryHistory: plan.EnableModelQueryHistory.ValueBool(),
		PrimaryProfileID:        int(plan.PrimaryProfileID.ValueInt64()),
		EnableDbtState:          enableDbtState,
	}
}

// applyPlanToEnvironment changes the environment read from the API into the one to send
// back: only what the plan changed compared to the state is touched, so that values the
// provider does not manage are returned to the API as they were.
func applyPlanToEnvironment(environment *dbt_cloud.Environment, plan EnvironmentResourceModel, state EnvironmentResourceModel) {
	if plan.Name.ValueString() != state.Name.ValueString() {
		environment.Name = plan.Name.ValueString()
	}

	// Compare to state, not the API: an equivalent spelling is planned as the state
	// value, so an unchanged version leaves a stored alias alone.
	if plan.DbtVersion.ValueString() != state.DbtVersion.ValueString() {
		environment.Dbt_Version = plan.DbtVersion.ValueString()
	}

	if plan.Type.ValueString() != state.Type.ValueString() {
		environment.Type = plan.Type.ValueString()
	}

	if plan.UseCustomBranch.ValueBool() != state.UseCustomBranch.ValueBool() {
		environment.Use_Custom_Branch = plan.UseCustomBranch.ValueBool()
	}

	if plan.CustomBranch.ValueString() != state.CustomBranch.ValueString() {
		// A removed custom branch is sent as an empty string.
		customBranch := plan.CustomBranch.ValueString()
		environment.Custom_Branch = &customBranch
	}

	if plan.DeploymentType.ValueString() != state.DeploymentType.ValueString() {
		deploymentType := plan.DeploymentType.ValueString()
		if deploymentType == "" {
			// Nil omits deployment_type in JSON; a pointer to "" sends "" and the API rejects it (issue #623).
			environment.DeploymentType = nil
		} else {
			environment.DeploymentType = &deploymentType
		}
	}

	if plan.EnableDbtState.ValueBool() != state.EnableDbtState.ValueBool() {
		enableDbtState := plan.EnableDbtState.ValueBool()
		environment.EnableDbtState = &enableDbtState
	}

	if plan.EnableModelQueryHistory.ValueBool() != state.EnableModelQueryHistory.ValueBool() {
		environment.EnableModelQueryHistory = plan.EnableModelQueryHistory.ValueBool()
	}

	environment.Credential_Id = plannedID(environment.Credential_Id, plan.CredentialID, state.CredentialID)
	environment.ExtendedAttributesID = plannedID(environment.ExtendedAttributesID, plan.ExtendedAttributesID, state.ExtendedAttributesID)
	environment.PrimaryProfileID = plannedID(environment.PrimaryProfileID, plan.PrimaryProfileID, state.PrimaryProfileID)

	// connection_id is never cleared: without one in the config, the API or the profile decides it.
	if !plan.ConnectionID.Equal(state.ConnectionID) && !plan.ConnectionID.IsNull() && !plan.ConnectionID.IsUnknown() {
		environment.ConnectionID = helper.Int64ToIntPointer(plan.ConnectionID.ValueInt64())
	}
}

// plannedID returns the id to send for an optional reference to another object:
//   - the planned id when it changed;
//   - nil, which leaves the key out of the request and clears the reference, when the id
//     was in the state and is null in the plan;
//   - the id the API has in every other case, including an unknown plan value.
func plannedID(current *int, plan types.Int64, state types.Int64) *int {
	if plan.Equal(state) || plan.IsUnknown() {
		return current
	}
	if plan.IsNull() {
		// state is not null here, or it would equal the plan
		return nil
	}
	id := int(plan.ValueInt64())
	return &id
}

// applyAPIManagedIDs stores the ids that the API decides, after any operation.
func applyAPIManagedIDs(model *EnvironmentResourceModel, environment *dbt_cloud.Environment, environmentID int) {
	model.EnvironmentID = types.Int64Value(int64(environmentID))
	model.ID = resourceID(model.ProjectID.ValueInt64(), model.EnvironmentID.ValueInt64())
	model.ConnectionID = connectionIDFromAPI(environment.ConnectionID)
	model.CredentialID = int64FromAPI(environment.Credential_Id)
	model.ExtendedAttributesID = int64FromAPI(environment.ExtendedAttributesID)

	// primary_profile_id is stored only when the configuration sets it, which is when the
	// model holds a known value. The API always returns a profile, creating one if needed,
	// and the id of a profile it created is an implementation detail that must stay out of
	// the state. The UseStateWhenConfigSet plan modifier makes the plan null when the
	// attribute is removed from the configuration.
	if model.PrimaryProfileID.IsNull() || model.PrimaryProfileID.IsUnknown() {
		model.PrimaryProfileID = types.Int64Null()
	} else {
		model.PrimaryProfileID = int64FromAPI(environment.PrimaryProfileID)
	}
}

// applyCreatedEnvironment turns the plan of a new environment into its state.
func applyCreatedEnvironment(plan *EnvironmentResourceModel, environment *dbt_cloud.Environment, environmentID int) {
	plan.ProjectID = types.Int64Value(int64(environment.Project_Id))
	plan.IsActive = types.BoolValue(environment.State == dbt_cloud.STATE_ACTIVE)
	plan.DbtVersion = helper.DbtVersionFromAPI(plan.DbtVersion, environment.Dbt_Version)

	if plan.Type.IsUnknown() {
		plan.Type = types.StringValue(environment.Type)
	}
	if plan.UseCustomBranch.IsUnknown() {
		plan.UseCustomBranch = types.BoolValue(environment.Use_Custom_Branch)
	}
	if plan.CustomBranch.IsUnknown() {
		plan.CustomBranch = types.StringPointerValue(environment.Custom_Branch)
	}
	if plan.DeploymentType.IsUnknown() {
		plan.DeploymentType = types.StringPointerValue(environment.DeploymentType)
	}

	plan.EnableModelQueryHistory = types.BoolValue(environment.EnableModelQueryHistory)
	plan.EnableDbtState = types.BoolPointerValue(environment.EnableDbtState)

	applyAPIManagedIDs(plan, environment, environmentID)
}

// applyReadEnvironment refreshes the state from the environment the API returned.
func applyReadEnvironment(state *EnvironmentResourceModel, environment *dbt_cloud.Environment, environmentID int) {
	state.ProjectID = types.Int64Value(int64(environment.Project_Id))
	state.Name = types.StringValue(environment.Name)
	state.IsActive = types.BoolValue(environment.State == dbt_cloud.STATE_ACTIVE)
	state.DbtVersion = helper.DbtVersionFromAPI(state.DbtVersion, environment.Dbt_Version)
	state.Type = types.StringValue(environment.Type)
	state.UseCustomBranch = types.BoolValue(environment.Use_Custom_Branch)
	if environment.Custom_Branch != nil {
		state.CustomBranch = types.StringPointerValue(environment.Custom_Branch)
	}
	// A generic environment has no deployment type, and the API returns null for it.
	// An empty string in state means the same thing, so it is kept as it is. Otherwise a
	// config that sets deployment_type = "" drifts to null on every read, and the plan
	// that follows never converges.
	if environment.DeploymentType != nil {
		state.DeploymentType = types.StringValue(*environment.DeploymentType)
	} else if state.DeploymentType.ValueString() != "" {
		state.DeploymentType = types.StringNull()
	}
	state.EnableModelQueryHistory = types.BoolValue(environment.EnableModelQueryHistory)
	state.EnableDbtState = types.BoolPointerValue(environment.EnableDbtState)

	applyAPIManagedIDs(state, environment, environmentID)
}

// environmentToDataSourceModel maps an environment returned by the API for the data sources.
// connection_id is left null, as both data sources have always done.
func environmentToDataSourceModel(environment dbt_cloud.Environment) EnvironmentDataSourceModel {
	return EnvironmentDataSourceModel{
		EnvironmentID:           int64FromAPI(environment.ID),
		ProjectID:               types.Int64Value(int64(environment.Project_Id)),
		CredentialsID:           int64FromAPI(environment.Credential_Id),
		Name:                    types.StringValue(environment.Name),
		DbtVersion:              types.StringValue(environment.Dbt_Version),
		Type:                    types.StringValue(environment.Type),
		UseCustomBranch:         types.BoolValue(environment.Use_Custom_Branch),
		CustomBranch:            types.StringPointerValue(environment.Custom_Branch),
		DeploymentType:          types.StringPointerValue(environment.DeploymentType),
		ExtendedAttributesID:    int64FromAPI(environment.ExtendedAttributesID),
		EnableModelQueryHistory: types.BoolValue(environment.EnableModelQueryHistory),
		EnableDbtState:          types.BoolPointerValue(environment.EnableDbtState),
		PrimaryProfileID:        int64FromAPI(environment.PrimaryProfileID),
	}
}
