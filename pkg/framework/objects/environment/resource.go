package environment

import (
	"context"
	"fmt"

	"github.com/dbt-labs/terraform-provider-dbtcloud/pkg/dbt_cloud"
	"github.com/dbt-labs/terraform-provider-dbtcloud/pkg/helper"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                = &environmentResource{}
	_ resource.ResourceWithConfigure   = &environmentResource{}
	_ resource.ResourceWithImportState = &environmentResource{}
)

func EnvironmentResource() resource.Resource {
	return &environmentResource{}
}

type environmentResource struct {
	client *dbt_cloud.Client
}

func (r *environmentResource) Metadata(
	_ context.Context,
	req resource.MetadataRequest,
	resp *resource.MetadataResponse,
) {
	resp.TypeName = req.ProviderTypeName + "_environment"
}

func (r *environmentResource) Read(
	ctx context.Context,
	req resource.ReadRequest,
	resp *resource.ReadResponse,
) {
	var state EnvironmentResourceModel

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	projectID := int(state.ProjectID.ValueInt64())
	environmentID := int(state.EnvironmentID.ValueInt64())

	environment, err := r.client.GetEnvironment(projectID, environmentID)
	if err != nil {
		if helper.HandleResourceNotFound(ctx, err, &resp.Diagnostics, &resp.State, "environment") {
			return
		}
		resp.Diagnostics.AddError(
			"Error getting the environment",
			describeError(projectID, environmentID, err),
		)
		return
	}

	applyReadEnvironment(&state, environment, environmentID)

	// The bindings are read only when the configuration manages them. The endpoint is not
	// available to every account, and bindings that Terraform does not manage, like a
	// primary profile it does not manage, stay out of the state.
	if !state.ConnectionProfiles.IsNull() {
		bound, err := r.client.GetEnvironmentProfileBindings(projectID, environmentID)
		switch {
		case dbt_cloud.IsEndpointNotFound(err):
			// Multi-adapter support is no longer enabled for the account: the bindings
			// cannot be read, and the state keeps them. The environment can still be
			// planned and updated, and the bindings are read again once the endpoint is back.
		case err != nil:
			resp.Diagnostics.AddError(
				"Error getting the connection profiles of the environment",
				describeBindingsError(projectID, environmentID, err),
			)
			return
		default:
			connectionProfiles, diags := bindingsToSet(bound.Bindings)
			resp.Diagnostics.Append(diags...)
			if resp.Diagnostics.HasError() {
				return
			}
			state.ConnectionProfiles = connectionProfiles
		}
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *environmentResource) Create(
	ctx context.Context,
	req resource.CreateRequest,
	resp *resource.CreateResponse,
) {
	var plan EnvironmentResourceModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	bindings, diags := bindingsFromSet(ctx, plan.ConnectionProfiles)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	request := newCreateEnvironmentRequest(plan)
	if bindings != nil {
		// Created with its primary profile, so that binding the profiles does not switch it.
		request.PrimaryProfileID = defaultProfileID(bindings)
	}

	environment, err := r.client.CreateEnvironment(request)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating the environment",
			fmt.Sprintf("Project %d: %s", plan.ProjectID.ValueInt64(), err.Error()),
		)
		return
	}
	if environment.Environment_Id == nil {
		resp.Diagnostics.AddError(
			"Error creating the environment",
			fmt.Sprintf("Project %d: the API did not return the ID of the new environment.", plan.ProjectID.ValueInt64()),
		)
		return
	}

	environmentID := *environment.Environment_Id
	applyCreatedEnvironment(&plan, environment, environmentID)

	if bindings != nil {
		projectID := int(plan.ProjectID.ValueInt64())
		plan.ConnectionProfiles, _, diags = r.bindProfiles(projectID, environmentID, bindings)
		resp.Diagnostics.Append(diags...)
		// The environment exists even if its profiles could not be bound: it is stored
		// without them, so that Terraform tracks it and the next apply can replace it.
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *environmentResource) Update(
	ctx context.Context,
	req resource.UpdateRequest,
	resp *resource.UpdateResponse,
) {
	var plan, state EnvironmentResourceModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	projectID := int(state.ProjectID.ValueInt64())
	environmentID := int(state.EnvironmentID.ValueInt64())

	envToUpdate, err := r.client.GetEnvironment(projectID, environmentID)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error getting the environment",
			describeError(projectID, environmentID, err),
		)
		return
	}

	applyPlanToEnvironment(envToUpdate, plan, state)

	updatedEnv, err := r.client.UpdateEnvironment(projectID, environmentID, *envToUpdate)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error updating environment",
			describeError(projectID, environmentID, err),
		)
		return
	}

	applyAPIManagedIDs(&plan, updatedEnv, environmentID)

	if !plan.ConnectionProfiles.Equal(state.ConnectionProfiles) {
		resp.Diagnostics.Append(r.updateBoundProfiles(ctx, &plan, state, updatedEnv)...)
	}

	// Stored even after an error above: the environment itself was updated.
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// updateBoundProfiles replaces the profiles bound to an environment that was just updated,
// and stores the result in plan. On failure plan keeps the bindings of the state.
func (r *environmentResource) updateBoundProfiles(
	ctx context.Context,
	plan *EnvironmentResourceModel,
	state EnvironmentResourceModel,
	updatedEnv *dbt_cloud.Environment,
) diag.Diagnostics {
	projectID := int(state.ProjectID.ValueInt64())
	environmentID := int(state.EnvironmentID.ValueInt64())
	removed := plan.ConnectionProfiles.IsNull()
	planned := plan.ConnectionProfiles
	plan.ConnectionProfiles = state.ConnectionProfiles

	bindings, diags := bindingsFromSet(ctx, planned)
	if diags.HasError() {
		return diags
	}
	if removed {
		// connection_profiles was removed from the configuration: the additional profile
		// is unbound. The API requires a default profile, so the primary profile that
		// the environment has now is kept, be it the one of primary_profile_id.
		if updatedEnv.PrimaryProfileID == nil {
			plan.ConnectionProfiles = nullConnectionProfiles()
			return diags
		}
		bindings = []dbt_cloud.ProfileBinding{{
			ConnectionProfileID: *updatedEnv.PrimaryProfileID,
			Tag:                 dbt_cloud.ProfileBindingTagDefault,
		}}
	}

	connectionProfiles, notFound, bindDiags := r.bindProfiles(projectID, environmentID, bindings)
	if removed && notFound {
		// Multi-adapter support is no longer enabled for the account: there is nothing
		// to unbind, and connection_profiles can leave the configuration.
		plan.ConnectionProfiles = nullConnectionProfiles()
		return diags
	}
	diags.Append(bindDiags...)
	if bindDiags.HasError() {
		return diags
	}
	if removed {
		plan.ConnectionProfiles = nullConnectionProfiles()
	} else {
		plan.ConnectionProfiles = connectionProfiles
	}

	// A new default profile changes the connection, the credential and the extended
	// attributes of the environment.
	refreshed, err := r.client.GetEnvironment(projectID, environmentID)
	if err != nil {
		diags.AddError(
			"Error getting the environment",
			describeError(projectID, environmentID, err),
		)
		return diags
	}
	applyAPIManagedIDs(plan, refreshed, environmentID)
	return diags
}

// bindProfiles replaces the profiles bound to an environment and returns them as the API
// stored them, for connection_profiles. The warnings of the API are returned as warnings.
// On failure it returns null and an error; notFound tells that the endpoint answered 404,
// as it does when multi-adapter support is not enabled for the account.
func (r *environmentResource) bindProfiles(
	projectID int,
	environmentID int,
	bindings []dbt_cloud.ProfileBinding,
) (connectionProfiles types.Set, notFound bool, diags diag.Diagnostics) {
	bound, err := r.client.UpdateEnvironmentProfileBindings(projectID, environmentID, bindings)
	if err != nil {
		diags.AddAttributeError(
			path.Root("connection_profiles"),
			"Error binding the connection profiles to the environment",
			describeBindingsError(projectID, environmentID, err),
		)
		return nullConnectionProfiles(), dbt_cloud.IsEndpointNotFound(err), diags
	}
	diags.Append(profileRunWarningDiagnostics(bound.Warnings)...)

	connectionProfiles, setDiags := bindingsToSet(bound.Bindings)
	diags.Append(setDiags...)
	return connectionProfiles, false, diags
}

func (r *environmentResource) Delete(
	ctx context.Context,
	req resource.DeleteRequest,
	resp *resource.DeleteResponse,
) {
	var state EnvironmentResourceModel

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	projectID := int(state.ProjectID.ValueInt64())
	environmentID := int(state.EnvironmentID.ValueInt64())

	if err := r.client.DeleteEnvironment(projectID, environmentID); err != nil {
		// If the resource is already deleted (404), treat as success
		if helper.HandleResourceNotFound(ctx, err, &resp.Diagnostics, &resp.State, "environment") {
			return
		}
		resp.Diagnostics.AddError(
			"Error deleting environment",
			describeError(projectID, environmentID, err),
		)
		return
	}
}

func describeError(projectID int, environmentID int, err error) string {
	return fmt.Sprintf("Environment %d of project %d: %s", environmentID, projectID, err.Error())
}

func (r *environmentResource) ImportState(
	ctx context.Context,
	req resource.ImportStateRequest,
	resp *resource.ImportStateResponse,
) {
	// The import ID is in the format "project_id:environment_id"
	projectID, environmentID, err := helper.SplitIDToInts(req.ID, "dbtcloud_environment")
	if err != nil {
		resp.Diagnostics.AddError("Error splitting environment ID", err.Error())
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), projectID)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("environment_id"), environmentID)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Set the id to match the import ID
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), types.StringValue(req.ID))...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Set connection_id to null so it is refreshed from the API on the next plan/apply
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("connection_id"), types.Int64Null())...)
}

func (r *environmentResource) Configure(
	_ context.Context,
	req resource.ConfigureRequest,
	resp *resource.ConfigureResponse,
) {
	client, diags := clientFromProviderData(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.client = client
}

// clientFromProviderData returns the API client the provider configured, or nil before
// the provider is configured.
func clientFromProviderData(providerData any) (*dbt_cloud.Client, diag.Diagnostics) {
	var diags diag.Diagnostics
	if providerData == nil {
		return nil, diags
	}

	client, ok := providerData.(*dbt_cloud.Client)
	if !ok {
		diags.AddError(
			"Unexpected provider data",
			fmt.Sprintf("Expected *dbt_cloud.Client, got %T. Please report this issue to the provider developers.", providerData),
		)
		return nil, diags
	}
	return client, diags
}
