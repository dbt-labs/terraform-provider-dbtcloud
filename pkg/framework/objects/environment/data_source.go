package environment

import (
	"context"
	"fmt"

	"github.com/dbt-labs/terraform-provider-dbtcloud/pkg/dbt_cloud"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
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

	// Only deployment environments have profile bindings. The endpoint answers 404 when
	// multi-adapter support is not enabled for the account: the attribute is then null.
	if environment.Type == "deployment" {
		bound, err := d.client.GetEnvironmentProfileBindings(
			int(config.ProjectID.ValueInt64()),
			int(config.EnvironmentID.ValueInt64()),
		)
		switch {
		case err == nil:
			connectionProfiles, diags := bindingsToSet(bound.Bindings)
			resp.Diagnostics.Append(diags...)
			if resp.Diagnostics.HasError() {
				return
			}
			state.ConnectionProfiles = connectionProfiles
		case !dbt_cloud.IsEndpointNotFound(err):
			resp.Diagnostics.AddError(
				"Error getting the connection profiles of the environment",
				fmt.Sprintf("Environment %s of project %s: %s", config.EnvironmentID, config.ProjectID, err.Error()),
			)
			return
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
