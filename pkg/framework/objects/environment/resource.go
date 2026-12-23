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

	environment, err := r.client.CreateEnvironment(newCreateEnvironmentRequest(plan))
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

	applyCreatedEnvironment(&plan, environment, *environment.Environment_Id)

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

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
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
