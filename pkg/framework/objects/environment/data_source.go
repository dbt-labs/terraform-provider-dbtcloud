package environment

import (
	"context"
	"fmt"

	"github.com/dbt-labs/terraform-provider-dbtcloud/pkg/dbt_cloud"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

var (
	_ datasource.DataSource              = &environmentDataSource{}
	_ datasource.DataSourceWithConfigure = &environmentDataSource{}
)

func EnvironmentDataSource() datasource.DataSource {
	return &environmentDataSource{}
}

type environmentDataSource struct {
	client *dbt_cloud.Client
}

func (d *environmentDataSource) Metadata(
	_ context.Context,
	req datasource.MetadataRequest,
	resp *datasource.MetadataResponse,
) {
	resp.TypeName = req.ProviderTypeName + "_environment"
}

func (d *environmentDataSource) Read(
	ctx context.Context,
	req datasource.ReadRequest,
	resp *datasource.ReadResponse,
) {
	var config SingleEnvironmentDataSourceModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	environment, err := d.client.GetEnvironment(
		int(config.ProjectID.ValueInt64()),
		int(config.EnvironmentID.ValueInt64()),
	)
	if err != nil {
		resp.Diagnostics.AddError(
			fmt.Sprintf("Did not find environment with this ID: %s", config.EnvironmentID),
			fmt.Sprintf("Project %s: %s", config.ProjectID, err.Error()),
		)
		return
	}

	state := SingleEnvironmentDataSourceModel{
		EnvironmentDataSourceModel: environmentToDataSourceModel(*environment),
		ConnectionProfiles:         nullConnectionProfiles(),
	}
	state.EnvironmentID = config.EnvironmentID
	state.ProjectID = config.ProjectID

	// Only deployment environments have profile bindings. The attribute is null when they
	// cannot be read, whatever the reason: the endpoint is not available when multi-adapter
	// support is not enabled for the account, and an environment that could be read before
	// connection_profiles existed must still be read.
	if environment.Type == "deployment" {
		bound, err := d.client.GetEnvironmentProfileBindings(
			int(config.ProjectID.ValueInt64()),
			int(config.EnvironmentID.ValueInt64()),
		)
		if err != nil {
			tflog.Warn(ctx, "Could not read the connection profiles of the environment, connection_profiles is null", map[string]any{
				"project_id":     config.ProjectID.ValueInt64(),
				"environment_id": config.EnvironmentID.ValueInt64(),
				"error":          err.Error(),
			})
		} else {
			connectionProfiles, diags := bindingsToSet(bound.Bindings)
			resp.Diagnostics.Append(diags...)
			if resp.Diagnostics.HasError() {
				return
			}
			state.ConnectionProfiles = connectionProfiles
		}
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (d *environmentDataSource) Configure(
	_ context.Context,
	req datasource.ConfigureRequest,
	resp *datasource.ConfigureResponse,
) {
	client, diags := clientFromProviderData(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.client = client
}
