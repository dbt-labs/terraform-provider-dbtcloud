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
	var config EnvironmentDataSourceModel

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

	state := environmentToDataSourceModel(*environment)
	state.EnvironmentID = config.EnvironmentID
	state.ProjectID = config.ProjectID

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
